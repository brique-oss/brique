/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package comm

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	securityruntime "brique_engine/engine/security/runtime"
	"brique_engine/engine/security/signer"
	"brique_engine/engine/security/wire"
	"brique_engine/engine/shared"
)

//brique:covers intention.export | The signed file profile has no expiry. The active communication policy controls inner payload encryption.
//brique:covers intention.export | The complete signed envelope is always encrypted to the recipient
//brique:covers intention.import | The durable anti-replay key is the recipient instance, sender principal and Intention identifier.
//brique:covers intention.import | reason=replay_duplicate
//brique:covers intention.import | reason=authentication_failed
//brique:covers intention.import | Admission is the external admission of a network Intention
//brique:covers intention.import | reason=rate_limited or external_capability_forbidden
//brique:covers intention.import | The file opens with the recipient's active or retained message key.
func TestIntentionFileFromLocalUIToExternalAdmission(t *testing.T) {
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
	if _, err := senderRuntime.Destination("browser-client", "", fixture.now); err == nil {
		t.Fatal("file-only peer unexpectedly has a network destination")
	}

	startUI := func(registry *junction.ContextCommRegistry, now time.Time) (*CommLoop, <-chan circulation.Message) {
		loop := NewCommLoop(&junction.ContextRegistry{CtxId: shared.RootContextID, CtxCommReg: registry}, nil)
		loop.externalReplyNow = func() time.Time { return now }
		result := make(chan circulation.Message, 2)
		loop.browserUI = map[string]func(circulation.Message) error{
			"local-test": func(message circulation.Message) error { result <- message; return nil },
		}
		registry.RegisterUI("local-test", shared.RootContextID)
		loop.Start()
		t.Cleanup(loop.Stop)
		return loop, result
	}
	sender, exported := startUI(senderRegistry, fixture.now)
	receiver, imported := startUI(fixture.registry, fixture.now.AddDate(3, 0, 0))
	target := make(chan junction.Delivery, 4)
	fixture.registry.Register("/root/catalog/child", target, "")

	perform := func(loop *CommLoop, responses <-chan circulation.Message, cap string, params map[string]any) map[string]any {
		t.Helper()
		in := circulation.Intention{
			IntentionID: circulation.NewIntentionID(),
			To:          circulation.Address{Context: shared.RootContextID, Cap: cap, Type: circulation.ValueTypeCommunication},
			From:        circulation.Address{Context: "@ui_fake:/file-block", Cap: "ui", Type: circulation.ValueTypeUser},
			Params:      params,
		}
		loop.routeIngress(circulation.Message{Kind: circulation.ValueKindIntention, Intention: in}, EndpointUI, "local-test")
		select {
		case result := <-responses:
			out := result.Intention
			if result.Kind != circulation.ValueKindIntention || out.AwaitResponse || out.IntentionID == in.IntentionID ||
				out.To.Context != "@ui_local-test:/file-block" || out.To.Cap != intentionFileResult ||
				out.Correlation == nil || out.Correlation.ParentIntentionID != in.IntentionID {
				t.Fatalf("unexpected local result: %+v", result)
			}
			return out.Params
		case <-time.After(2 * time.Second):
			t.Fatalf("no local result for %s", cap)
			return nil
		}
	}
	export := func(id, capability string) []byte {
		t.Helper()
		result := perform(sender, exported, intentionExport, map[string]any{
			"principal_id": "browser-client",
			"intention": map[string]any{
				"intention_id": id, "await_response": false,
				"to":           map[string]any{"context": "/root/catalog/child", "cap": capability, "type": "user"},
				"from":         map[string]any{"context": "/fake-sender", "type": "user"},
				"params":       map[string]any{"large_integer": json.Number("9007199254740993")},
				"element_refs": []any{map[string]any{"context": "/root/catalog", "id": "sample", "kind": "schema"}},
			},
		})
		if result["ok"] != true {
			t.Fatalf("file export failed: %v", result)
		}
		encoded, err := json.Marshal(result["envelope"])
		if err != nil {
			t.Fatal(err)
		}
		return encoded
	}

	id := circulation.NewIntentionID()
	envelope := export(id, "sample.echo")
	var container map[string]string
	if err := json.Unmarshal(envelope, &container); err != nil || len(container) != 3 ||
		container["format"] != "brique-encrypted-intention-file" || container["version"] != "1" || container["ciphertext"] == "" {
		t.Fatalf("unexpected public file fields: %v, %v", container, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	signed, err := wire.OpenIntentionFile(ctx, envelope, receiverRuntime.Signers())
	if err != nil {
		t.Fatal(err)
	}
	receiver.admitSignedExternalEnvelope(signedExternalIngressItem{Envelope: envelope})
	receiver.admitSignedExternalEnvelope(signedExternalIngressItem{Envelope: signed})
	if len(target) != 0 {
		t.Fatal("HTTP entry accepted a file envelope")
	}
	acceptFile := func(raw []byte) map[string]any {
		return perform(receiver, imported, intentionImport, map[string]any{"envelope": string(raw)})
	}
	if result := acceptFile(envelope); result["ok"] != true {
		t.Fatalf("old file was not admitted: %v", result)
	}
	select {
	case delivery := <-target:
		message, _ := delivery.Message()
		authority, external := delivery.ExternalAdmission()
		in := message.Intention
		if !external || authority.PrincipalID() != "partner-a" || in.IntentionID != id || in.AwaitResponse ||
			in.From.Context != "@ext_partner-a:/root" || in.Params["large_integer"] != json.Number("9007199254740993") || len(in.ElementRefs) != 1 {
			t.Fatalf("incorrect admitted file: %+v, external=%v", in, external)
		}
	default:
		t.Fatal("admitted file did not reach target")
	}
	if result := acceptFile(envelope); result["reason"] != "replay_duplicate" {
		t.Fatalf("repeat was not refused: %v", result)
	}
	rewrapped := export(id, "sample.echo")
	if bytes.Equal(envelope, rewrapped) {
		t.Fatal("two exports reused the same ciphertext")
	}
	if result := acceptFile(rewrapped); result["reason"] != "replay_duplicate" {
		t.Fatalf("fresh outer ciphertext hid a replay: %v", result)
	}
	if result := acceptFile(signed); result["reason"] != "replay_duplicate" {
		t.Fatalf("legacy signed file did not reach the shared replay check: %v", result)
	}
	if result := acceptFile(export(id, "sample.child")); result["reason"] != "replay_conflict" {
		t.Fatalf("conflicting identifier was not refused: %v", result)
	}
	if result := acceptFile(export(circulation.NewIntentionID(), "sample.ungranted")); result["reason"] != "external_capability_forbidden" {
		t.Fatalf("ungranted capacity was not refused: %v", result)
	}
	if result := perform(sender, exported, intentionImport, map[string]any{"envelope": string(envelope)}); result["reason"] != "authentication_failed" {
		t.Fatalf("wrong audience was not rejected: %v", result)
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(container["ciphertext"])
	if err != nil {
		t.Fatal(err)
	}
	ciphertext[len(ciphertext)-1] ^= 1
	container["ciphertext"] = base64.RawURLEncoding.EncodeToString(ciphertext)
	raw, err := json.Marshal(container)
	if err != nil {
		t.Fatal(err)
	}
	if result := acceptFile(raw); result["reason"] != "authentication_failed" {
		t.Fatalf("tampering was not rejected: %v", result)
	}
	var forged wire.Envelope
	if err := json.Unmarshal(signed, &forged); err != nil {
		t.Fatal(err)
	}
	forged.Signature = base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
	forgedJSON, err := json.Marshal(forged)
	if err != nil {
		t.Fatal(err)
	}
	forgedFile, err := wire.SealIntentionFile(
		forgedJSON, receiverRuntime.Signers().Active().Descriptor().PublicKey, wire.MaxEnvelopeBytes,
	)
	if err != nil {
		t.Fatal(err)
	}
	if result := acceptFile(forgedFile); result["reason"] != "authentication_failed" {
		t.Fatalf("outer encryption bypassed verification of the signed envelope: %v", result)
	}
	if len(target) != 0 {
		t.Fatal("a refused Intention was dispatched")
	}

	// A file can be exported under the same ID as a previously delivered HTTP
	// Intention. The envelope hashes differ, but the replay key must match.
	networkID := circulation.NewIntentionID()
	networkFixture := fixture
	networkFixture.now = receiver.externalReplyTime()
	networkEnvelope := signedIngressEnvelopeAwaiting(t, networkFixture, networkID, "/root/catalog/child", "sample.echo", nil, false)
	if result := acceptFile(networkEnvelope); result["reason"] != "authentication_failed" {
		t.Fatalf("file action accepted an HTTP envelope: %v", result)
	}
	receiver.admitSignedExternalEnvelope(signedExternalIngressItem{Envelope: networkEnvelope})
	if len(target) != 1 {
		t.Fatal("HTTP Intention was not dispatched")
	}
	<-target
	if result := acceptFile(export(networkID, "sample.echo")); result["reason"] != "replay_conflict" || len(target) != 0 {
		t.Fatalf("HTTP Intention was dispatched twice: %v", result)
	}
}
