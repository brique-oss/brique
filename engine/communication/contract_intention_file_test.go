/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package comm

// Contract tests of intention.export and intention.import
// (engine/communication/capacity/intention.*.json).

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	securityruntime "brique_engine/engine/security/runtime"
	"brique_engine/engine/security/signer"
	"brique_engine/engine/security/wire"
	"brique_engine/engine/shared"
)

// fileSide is one instance's root Communication loop with a local UI.
type fileSide struct {
	loop    *CommLoop
	results chan circulation.Message
	mu      sync.Mutex
	traces  []circulation.TraceWire
}

func (s *fileSide) rejects() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []string{}
	for _, tw := range s.traces {
		if tw.TraceKind == circulation.ValueTraceCommReject {
			out = append(out, tw.ReasonCode)
		}
	}
	return out
}

type fileWorld struct {
	t        *testing.T
	fixture  commWrapperFixture
	sender   *fileSide
	receiver *fileSide
	target   chan junction.Delivery
	senderRT *securityruntime.Runtime
}

func newFileWorld(t *testing.T) *fileWorld {
	t.Helper()
	fixture, _, _ := newSignedExternalTestLoop(t)
	senderKey, err := signer.New(signer.Descriptor{
		Name: "sender", KeyID: fixture.keyID, Algorithm: signer.AlgorithmEd25519,
		PublicKey: fixture.privateKey.Public().(ed25519.PublicKey), Provider: "test",
	}, &commSigningBackend{privateKey: fixture.privateKey}, signer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	receiverRuntime := fixture.registry.SecurityRuntime()
	senderRuntime := newBrowserRemoteRuntimeWithPeer(t, fixture.now, senderKey, receiverRuntime.Signers().Active(),
		securityruntime.Peer{PrincipalID: "browser-client", AudienceInstanceID: receiverRuntime.InstanceID()})
	senderRegistry := junction.NewContextCommRegistry()
	if err := senderRegistry.InstallSecurityRuntime(senderRuntime); err != nil {
		t.Fatal(err)
	}
	start := func(registry *junction.ContextCommRegistry, now time.Time) *fileSide {
		side := &fileSide{results: make(chan circulation.Message, 8)}
		traceCh := make(chan junction.Delivery, 64)
		frame := &junction.ContextRegistry{CtxId: shared.RootContextID, CtxCommReg: registry,
			TraceEnabled: true, TraceLevel: configuration.ValueConfigTraceLevelDebug,
			FamIn: junction.FamiliesInChanRegistry{shared.FamilyTrace: traceCh}}
		go func() {
			for d := range traceCh {
				if m, ok := d.Message(); ok {
					side.mu.Lock()
					side.traces = append(side.traces, m.Trace)
					side.mu.Unlock()
				}
			}
		}()
		side.loop = NewCommLoop(frame, nil)
		side.loop.externalReplyNow = func() time.Time { return now }
		side.loop.browserUI = map[string]func(circulation.Message) error{
			"local-test": func(message circulation.Message) error { side.results <- message; return nil },
		}
		registry.RegisterUI("local-test", shared.RootContextID)
		side.loop.Start()
		t.Cleanup(side.loop.Stop)
		return side
	}
	w := &fileWorld{t: t, fixture: fixture, senderRT: senderRuntime,
		sender: start(senderRegistry, fixture.now), receiver: start(fixture.registry, fixture.now.AddDate(3, 0, 0)),
		target: make(chan junction.Delivery, 8)}
	fixture.registry.Register("/root/catalog/child", w.target, "")
	return w
}

func fileCall(capability string, await bool, from string, params map[string]any) circulation.Intention {
	return circulation.Intention{
		IntentionID: circulation.NewIntentionID(), AwaitResponse: await, Params: params,
		To:   circulation.Address{Context: shared.RootContextID, Cap: capability, Type: circulation.ValueTypeCommunication},
		From: circulation.Address{Context: circulation.ContextID(from), Cap: "ui", Type: circulation.ValueTypeUser},
	}
}

// perform sends a file action from the UI block and returns its single result.
func (w *fileWorld) perform(side *fileSide, in circulation.Intention) map[string]any {
	w.t.Helper()
	side.loop.routeIngress(circulation.Message{Kind: circulation.ValueKindIntention, Intention: in}, EndpointUI, "local-test")
	select {
	case result := <-side.results:
		out := result.Intention
		if result.Kind != circulation.ValueKindIntention || out.AwaitResponse || out.To.Cap != intentionFileResult ||
			out.Correlation == nil || out.Correlation.ParentIntentionID != in.IntentionID || out.Params["action"] != in.To.Cap {
			w.t.Fatalf("not an intention.file.result for %s: %+v", in.To.Cap, result)
		}
		select {
		case extra := <-side.results:
			w.t.Fatalf("a second result: %+v", extra)
		case <-time.After(30 * time.Millisecond):
		}
		return out.Params
	case <-time.After(5 * time.Second):
		w.t.Fatalf("no result for %s %v", in.To.Cap, side.rejects())
		return nil
	}
}

func (w *fileWorld) refused(side *fileSide, in circulation.Intention, reason string) {
	w.t.Helper()
	before := len(side.rejects())
	result := w.perform(side, in)
	if result["ok"] != false || result["reason"] != reason {
		w.t.Fatalf("%s: expected refusal %s, got %v", in.To.Cap, reason, result)
	}
	deadline := time.Now().Add(time.Second)
	for {
		rejects := side.rejects()
		for _, got := range rejects[before:] {
			if got == reason {
				return
			}
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("%s refusal %s not traced CommReject: %v", in.To.Cap, reason, rejects[before:])
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func exportParams(id, toContext, capability string, extra map[string]any) map[string]any {
	intention := map[string]any{
		"intention_id": id, "await_response": false,
		"to":   map[string]any{"context": toContext, "cap": capability, "type": "user"},
		"from": map[string]any{"context": "/fake-sender", "type": "user"},
	}
	for k, v := range extra {
		intention[k] = v
	}
	return map[string]any{"principal_id": "browser-client", "intention": intention}
}

func (w *fileWorld) export(id, toContext, capability string) string {
	w.t.Helper()
	result := w.perform(w.sender, fileCall(intentionExport, false, "@ui_fake:/file-block", exportParams(id, toContext, capability, nil)))
	if result["ok"] != true {
		w.t.Fatalf("export: %v", result)
	}
	raw, _ := json.Marshal(result["envelope"])
	return string(raw)
}

//brique:covers intention.export | Only a trusted local UI may call it
//brique:covers intention.import | Only a trusted local UI may call it
//brique:covers intention.export | The call uses await_response=false. A call with await_response=true is answered with code invalid, reason file_response_not_allowed
//brique:covers intention.import | The call uses await_response=false. A call with await_response=true is answered with code invalid, reason file_response_not_allowed
func TestIntentionFileContractAdmitsOnlyALocalUIThatDoesNotWait(t *testing.T) {
	w := newFileWorld(t)
	for _, capability := range []string{intentionExport, intentionImport} {
		before := len(w.sender.rejects())
		// Not a UI block, or not through the UI endpoint: dropped and traced, never answered.
		for _, attempt := range []struct{ from, endpoint string }{{"/root/catalog", EndpointInnerCtx}, {"@ui_fake:/file-block", EndpointWrapper}, {"@ui_fake:/file-block", EndpointOuterCtx}} {
			w.sender.loop.routeIngress(circulation.Message{Kind: circulation.ValueKindIntention,
				Intention: fileCall(capability, false, attempt.from, exportParams("x", "/root/catalog/child", "sample.echo", nil))}, attempt.endpoint, "local-test")
		}
		select {
		case got := <-w.sender.results:
			t.Fatalf("%s answered a caller that is not a local UI: %+v", capability, got)
		case <-time.After(100 * time.Millisecond):
		}
		// The Context caller reaches the file action and is refused there; the
		// other endpoints refuse even earlier, with their own reason.
		if rejects := w.sender.rejects()[before:]; len(rejects) != 3 || rejects[0] != "file_local_ui_required" {
			t.Fatalf("%s: rejects %v", capability, rejects)
		}

		// await_response=true: one invalid answer, nothing else.
		in := fileCall(capability, true, "@ui_fake:/file-block", exportParams("y", "/root/catalog/child", "sample.echo", nil))
		w.sender.loop.routeIngress(circulation.Message{Kind: circulation.ValueKindIntention, Intention: in}, EndpointUI, "local-test")
		select {
		case got := <-w.sender.results:
			if got.Kind != circulation.ValueKindResponse || got.Response.IntentionID != in.IntentionID || got.Response.Error == nil ||
				got.Response.Error.Code != circulation.ValueCodeInvalid || got.Response.Error.Details[circulation.KeyReason] != "file_response_not_allowed" {
				t.Fatalf("%s with await_response=true: %+v", capability, got)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s with await_response=true was not answered", capability)
		}
		select {
		case got := <-w.sender.results:
			t.Fatalf("%s with await_response=true did more: %+v", capability, got)
		case <-time.After(100 * time.Millisecond):
		}
	}
}

//brique:covers intention.export | Every call that passes the two checks above ends with exactly one intention.file.result Intention
//brique:covers intention.export | reason=file_recipient_required
//brique:covers intention.export | reason=external_peer_unknown
//brique:covers intention.export | reason=invalid_file_intention
//brique:covers intention.export | reason=payload_too_large
//brique:covers intention.export | The exported Intention keeps its identifier. Communication does not send it over HTTP
//brique:covers intention.export | The calling UI block receives intention.file.result with action=intention.export, ok=true and the encrypted envelope.
//brique:covers intention.export | The complete signed envelope is always encrypted to the recipient
func TestIntentionExportContract(t *testing.T) {
	w := newFileWorld(t)
	call := func(params map[string]any) circulation.Intention {
		return fileCall(intentionExport, false, "@ui_fake:/file-block", params)
	}
	params := exportParams(circulation.NewIntentionID(), "/root/catalog/child", "sample.echo", nil)
	delete(params, "principal_id")
	w.refused(w.sender, call(params), "file_recipient_required")
	params = exportParams(circulation.NewIntentionID(), "/root/catalog/child", "sample.echo", nil)
	params["principal_id"] = "nobody-known"
	w.refused(w.sender, call(params), "external_peer_unknown")
	w.refused(w.sender, call(map[string]any{"principal_id": "browser-client", "intention": "not an object"}), "invalid_file_intention")
	w.refused(w.sender, call(exportParams(circulation.NewIntentionID(), "/root/catalog/child", "sample.echo", map[string]any{"await_response": true})), "invalid_file_intention")
	// Within the ingress limit, but too large for a signed file.
	huge := strings.Repeat("z", wire.MaxPayloadBytes+1)
	w.refused(w.sender, call(exportParams(circulation.NewIntentionID(), "/root/catalog/child", "sample.echo", map[string]any{"params": map[string]any{"blob": huge}})), "payload_too_large")

	id := circulation.NewIntentionID()
	envelope := w.export(id, "/root/catalog/child", "sample.echo")
	var outer map[string]string
	if err := json.Unmarshal([]byte(envelope), &outer); err != nil || len(outer) != 3 || outer["ciphertext"] == "" {
		t.Fatalf("the outer file exposes more than format, version and ciphertext: %v", outer)
	}
	if strings.Contains(envelope, id) || strings.Contains(envelope, "sample.echo") || strings.Contains(envelope, w.fixture.keyID) {
		t.Fatal("the outer file shows the Intention, its capacity or the signing key")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	signed, err := wire.OpenIntentionFile(ctx, []byte(envelope), w.fixture.registry.SecurityRuntime().Signers())
	if err != nil {
		t.Fatal(err)
	}
	var inner wire.Envelope
	if err := json.Unmarshal(signed, &inner); err != nil {
		t.Fatal(err)
	}
	var protected wire.Protected
	if err := json.Unmarshal(inner.Protected, &protected); err != nil || protected.IntentionID != id || protected.ExpiresAtMS != "" {
		t.Fatalf("the signed file keeps the identifier and has no expiry: %+v, %v", protected, err)
	}
	if len(w.target) != 0 {
		t.Fatal("the export dispatched the Intention")
	}
}

//brique:covers intention.import | Every call that passes the two checks above ends with exactly one intention.file.result Intention
//brique:covers intention.import | Nothing is dispatched on any refusal; the UI block receives ok=false with the reason.
//brique:covers intention.import | reason=invalid_file_envelope
//brique:covers intention.import | reason=authentication_failed
//brique:covers intention.import | reason=rate_limited or external_capability_forbidden
//brique:covers intention.import | An Intention refused for rate or rights is not recorded in the anti-replay ledger
//brique:covers intention.import | reason=replay_duplicate: the same Intention was already admitted
//brique:covers intention.import | A newly admitted Intention is dispatched once under the authenticated external principal
func TestIntentionImportContract(t *testing.T) {
	w := newFileWorld(t)
	importing := func(envelope any) circulation.Intention {
		return fileCall(intentionImport, false, "@ui_fake:/file-block", map[string]any{"envelope": envelope})
	}
	w.refused(w.receiver, importing(42), "invalid_file_envelope")
	w.refused(w.receiver, importing([]any{"x"}), "invalid_file_envelope")
	w.refused(w.receiver, importing("not a file"), "authentication_failed")
	w.refused(w.receiver, importing(map[string]any{"format": "brique-encrypted-intention-file", "version": "1", "ciphertext": "AAAA"}), "authentication_failed")

	// Not granted: refused, not dispatched, and judged again on the next import.
	forbidden := w.export(circulation.NewIntentionID(), "/root/catalog/child", "sample.ungranted")
	w.refused(w.receiver, importing(forbidden), "external_capability_forbidden")
	w.refused(w.receiver, importing(forbidden), "external_capability_forbidden")

	// A destination that cannot take it.
	w.refused(w.receiver, importing(w.export(circulation.NewIntentionID(), "/root/catalog/nowhere", "sample.echo")), circulation.ValueReasonContextUnreachable)
	if len(w.target) != 0 {
		t.Fatal("a refused file was dispatched")
	}

	// Admitted: dispatched once, traced CommIngress, as an object envelope too.
	id := circulation.NewIntentionID()
	var envelope map[string]any
	_ = json.Unmarshal([]byte(w.export(id, "/root/catalog/child", "sample.echo")), &envelope)
	if result := w.perform(w.receiver, importing(envelope)); result["ok"] != true {
		t.Fatalf("import: %v", result)
	}
	select {
	case delivery := <-w.target:
		authority, external := delivery.ExternalAdmission()
		message, _ := delivery.Message()
		if !external || authority.PrincipalID() != "partner-a" || message.Intention.IntentionID != id {
			t.Fatalf("dispatched: %+v external=%v", message.Intention, external)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the admitted file was not dispatched")
	}
	w.receiver.mu.Lock()
	ingress := false
	for _, tw := range w.receiver.traces {
		ingress = ingress || (tw.TraceKind == circulation.ValueTraceCommIngress && tw.IntentionId == id)
	}
	w.receiver.mu.Unlock()
	if !ingress {
		t.Fatal("the admitted file was not traced CommIngress")
	}
	w.refused(w.receiver, importing(envelope), "replay_duplicate")
	if len(w.target) != 0 {
		t.Fatal("a duplicate was dispatched")
	}
}

//brique:covers intention.export | reason=security_runtime_unavailable: no active trust
//brique:covers intention.import | reason=security_runtime_unavailable, file_action_queue_full or file_action_failed
//brique:covers intention.export | Every call that passes the two checks above ends with exactly one intention.file.result Intention
func TestIntentionFileContractWithoutTrustRefusesAndTraces(t *testing.T) {
	traceCh := make(chan junction.Delivery, 16)
	results := make(chan circulation.Message, 4)
	registry := junction.NewContextCommRegistry()
	loop := NewCommLoop(&junction.ContextRegistry{CtxId: shared.RootContextID, CtxCommReg: registry,
		TraceEnabled: true, TraceLevel: configuration.ValueConfigTraceLevelDebug,
		FamIn: junction.FamiliesInChanRegistry{shared.FamilyTrace: traceCh}}, nil)
	loop.browserUI = map[string]func(circulation.Message) error{"local-test": func(m circulation.Message) error { results <- m; return nil }}
	registry.RegisterUI("local-test", shared.RootContextID)
	loop.Start()
	t.Cleanup(loop.Stop)
	for _, capability := range []string{intentionExport, intentionImport} {
		in := fileCall(capability, false, "@ui_fake:/file-block", map[string]any{"principal_id": "p", "envelope": "x"})
		loop.routeIngress(circulation.Message{Kind: circulation.ValueKindIntention, Intention: in}, EndpointUI, "local-test")
		select {
		case got := <-results:
			if got.Intention.Params["ok"] != false || got.Intention.Params["reason"] != "security_runtime_unavailable" {
				t.Fatalf("%s without trust: %+v", capability, got.Intention.Params)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s without trust: no result", capability)
		}
		traced := false
		for deadline := time.Now().Add(time.Second); !traced && time.Now().Before(deadline); {
			select {
			case d := <-traceCh:
				m, _ := d.Message()
				traced = m.Trace.TraceKind == circulation.ValueTraceCommReject && m.Trace.ReasonCode == "security_runtime_unavailable" && m.Trace.IntentionId == in.IntentionID
			case <-time.After(20 * time.Millisecond):
			}
		}
		if !traced {
			t.Fatalf("%s: the refusal was not traced CommReject", capability)
		}
	}
}

// forgeFile signs and encrypts a file the export action would refuse to build,
// with the sender's real key, so only the receiver's admission can refuse it.
func (w *fileWorld) forgeFile(intention circulation.Intention) string {
	w.t.Helper()
	now := w.fixture.now
	payload, err := json.Marshal(circulation.Message{Kind: circulation.ValueKindIntention, TS: now.Format(time.RFC3339Nano), Intention: intention})
	if err != nil {
		w.t.Fatal(err)
	}
	destination, err := w.senderRT.FileDestination("browser-client", now)
	if err != nil {
		w.t.Fatal(err)
	}
	var recipient *wire.Recipient
	if w.senderRT.Trust().Active().PeerRequiresSeal("browser-client") {
		recipient = &wire.Recipient{KeyID: destination.Key.KeyID, PublicKey: destination.Key.PublicKey}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	built, err := wire.BuildFileIntention(ctx, w.senderRT.Signers().Active(), wire.ClearIntention{
		AudienceInstanceID: destination.Peer.AudienceInstanceID, IntentionID: intention.IntentionID,
		IssuedAt: now, Payload: payload, Seal: recipient,
	})
	if err != nil {
		w.t.Fatal(err)
	}
	envelope, err := wire.SealIntentionFile(built.Bytes(), destination.Key.PublicKey, wire.MaxEnvelopeBytes)
	if err != nil {
		w.t.Fatal(err)
	}
	return string(envelope)
}

//brique:covers intention.import | reason=invalid_authenticated_intention or file_response_not_allowed
func TestIntentionImportContractRefusesAnInvalidEmbeddedIntention(t *testing.T) {
	w := newFileWorld(t)
	importing := func(envelope string) circulation.Intention {
		return fileCall(intentionImport, false, "@ui_fake:/file-block", map[string]any{"envelope": envelope})
	}
	to := circulation.Address{Context: "/root/catalog/child", Cap: "sample.echo", Type: circulation.ValueTypeUser}
	from := circulation.Address{Context: "/fake-sender", Type: circulation.ValueTypeUser}

	waiting := circulation.Intention{IntentionID: circulation.NewIntentionID(), AwaitResponse: true, To: to, From: from}
	w.refused(w.receiver, importing(w.forgeFile(waiting)), "file_response_not_allowed")

	nowhere := circulation.Intention{IntentionID: circulation.NewIntentionID(), From: from,
		To: circulation.Address{Cap: "sample.echo", Type: circulation.ValueTypeUser}}
	w.refused(w.receiver, importing(w.forgeFile(nowhere)), "invalid_authenticated_intention")
	if len(w.target) != 0 {
		t.Fatal("an invalid embedded Intention was dispatched")
	}

	// The same forge with a valid Intention is admitted: the refusals above
	// come from the embedded Intention, not from the forged file.
	valid := circulation.Intention{IntentionID: circulation.NewIntentionID(), To: to, From: from}
	if result := w.perform(w.receiver, importing(w.forgeFile(valid))); result["ok"] != true {
		t.Fatalf("a valid forged file was refused: %v", result)
	}
}
