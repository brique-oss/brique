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

package trace

// Contract tests of trace.user (engine/trace/capacity/trace.user.json).

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
)

// traceUserCall sends one trace.user Intention to a running loop and returns its answer.
func traceUserCall(t *testing.T, h *traceFamilyN2Harness, in circulation.Intention) circulation.Response {
	t.Helper()
	h.loop.deliveryIn <- localTestDelivery(circulation.Message{Kind: circulation.ValueKindIntention, Intention: in})
	out := recvTraceFamilyMsg(t, h.commCh, "trace.user answer")
	if out.Kind != circulation.ValueKindResponse || out.Response.IntentionID != in.IntentionID {
		t.Fatalf("trace.user answer: %#v", out)
	}
	return out.Response
}

func traceUserFails(t *testing.T, resp circulation.Response, code, reason, field string) {
	t.Helper()
	if resp.Status != circulation.ValueStatusError || resp.Error == nil || resp.Error.Code != code ||
		resp.Error.Origin != circulation.ValueOriginTrace || resp.Error.Details[circulation.KeyReason] != reason {
		t.Fatalf("expected %s/%q, got %#v", code, reason, resp)
	}
	if field != "" && resp.Error.Details["field"] != field {
		t.Fatalf("expected details.field=%s, got %#v", field, resp.Error.Details)
	}
}

func userEvents(t *testing.T, dir string) []circulation.TraceWire {
	t.Helper()
	out := []circulation.TraceWire{}
	for _, event := range readAllTraceEvents(t, dir) {
		if event.TraceKind == configuration.ValueConfigTraceLevelUser {
			out = append(out, event)
		}
	}
	return out
}

//brique:covers trace.user | The capability never exposes the trace JSONL internals to the caller.
//brique:covers trace.user | The trace event, when admitted, is local to the addressed context, and its family is the caller's type.
//brique:covers trace.user | The response reports admission into the trace pipeline, not durable write completion.
//brique:covers trace.user | user_text, reason_code and intention_id are trimmed of surrounding whitespace before any check
//brique:covers trace.user | On success, the response payload contains status=ok, accepted, and trace_kind=user.
//brique:covers trace.user | When accepted is true, one user trace event has entered the local trace ingestion pipeline.
func TestTraceUserContractAdmitsOneLocalEvent(t *testing.T) {
	h := newTraceFamilyN2Harness(t, true)
	in := userTraceIntention("call-1", map[string]any{"user_text": "  wrapper note  ", "reason_code": " debug_note ", "intention_id": "  "})
	in.To.Context = "/ctx/elsewhere"
	in.Correlation = &circulation.Correlation{ParentIntentionID: "parent-1", RootIntentionID: "root-1"}
	resp := traceUserCall(t, h, in)
	want := map[string]any{"status": circulation.ValueStatusOK, "accepted": true, "trace_kind": "user"}
	if resp.Status != circulation.ValueStatusOK || len(resp.Payload) != len(want) {
		t.Fatalf("trace.user payload: %#v", resp)
	}
	for key, value := range want {
		if resp.Payload[key] != value {
			t.Fatalf("trace.user payload %s: %#v", key, resp.Payload)
		}
	}
	if raw, _ := json.Marshal(resp.Payload); strings.Contains(string(raw), h.dir) || strings.Contains(string(raw), ".jsonl") {
		t.Fatalf("the answer exposes the trace files: %s", raw)
	}

	waitTraceFamilyPred(t, 2*time.Second, func() bool { return len(userEvents(t, h.dir)) == 1 }, "user event persisted")
	event := userEvents(t, h.dir)[0]
	if event.ContextID != h.frame.CtxId || event.Family != circulation.ValueTypeExecution || event.UserText != "wrapper note" ||
		event.ReasonCode != "debug_note" || event.IntentionId != "call-1" || event.ParentIntentionId != "parent-1" || event.RootIntentionId != "root-1" {
		t.Fatalf("user event: %#v", event)
	}

	// An explicit intention_id is kept; a caller without type is traced as the trace family.
	in = userTraceIntention("call-2", map[string]any{"user_text": "second", "intention_id": " flow-7 ", "trace_kind": "user"})
	in.From.Type = ""
	if resp := traceUserCall(t, h, in); resp.Payload["accepted"] != true {
		t.Fatalf("second call: %#v", resp)
	}
	waitTraceFamilyPred(t, 2*time.Second, func() bool { return len(userEvents(t, h.dir)) == 2 }, "second user event persisted")
	second := userEvents(t, h.dir)[1]
	if second.IntentionId != "flow-7" || second.Family != circulation.ValueOriginTrace {
		t.Fatalf("second user event: %#v", second)
	}
}

//brique:covers trace.user | When accepted is false, the request was well-formed but tracing is off or the local user trace gate declines it
func TestTraceUserContractADeclinedEventIsAcknowledgedAndNotWritten(t *testing.T) {
	for name, cfg := range map[string]map[string]any{
		"tracing off":   {configuration.KeyTraceEnabled: false},
		"gate declines": {configuration.KeyTraceLevel: configuration.ValueConfigTraceLevelMinimal},
	} {
		commCh := make(chan circulation.Message, 8)
		dir := t.TempDir()
		l := NewTraceLoop(ingestFrame(dir, commCh), ingestCfg(cfg))
		l.handleUserTraceIntention(userTraceIntention("declined", map[string]any{"user_text": "note"}), l.cfg.Enabled)
		out := recvTraceFamilyMsg(t, commCh, name)
		if out.Response.Status != circulation.ValueStatusOK || out.Response.Payload["accepted"] != false || out.Response.Payload["trace_kind"] != "user" {
			t.Fatalf("%s: %#v", name, out.Response)
		}
		if l.ring != nil && l.ring.count != 0 {
			t.Fatalf("%s: a declined event entered the ring", name)
		}
	}
}

//brique:covers trace.user | code invalid, reason "payload is missing"
//brique:covers trace.user | code invalid, reason "payload is invalid", details.field=trace_kind
//brique:covers trace.user | code invalid, reason payload_too_large
//brique:covers trace.user | code not_found, reason unknown_cap
func TestTraceUserContractRejectsMalformedCallsWithoutWriting(t *testing.T) {
	h := newTraceFamilyN2Harness(t, true)
	for _, params := range []map[string]any{nil, {}, {"user_text": "   "}, {"user_text": 3}, {"reason_code": "x"}} {
		traceUserFails(t, traceUserCall(t, h, userTraceIntention("missing", params)), circulation.ValueCodeInvalid, circulation.ValueReasonMissingPayload, "user_text")
	}
	for _, kind := range []any{"debug", "", 1, nil} {
		traceUserFails(t, traceUserCall(t, h, userTraceIntention("kind", map[string]any{"user_text": "x", "trace_kind": kind})),
			circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPayload, "trace_kind")
	}
	for field, params := range map[string]map[string]any{
		"user_text":    {"user_text": strings.Repeat("u", maxUserTextBytes+1)},
		"reason_code":  {"user_text": "x", "reason_code": strings.Repeat("r", maxReasonCodeBytes+1)},
		"intention_id": {"user_text": "x", "intention_id": strings.Repeat("i", maxTraceIDBytes+1)},
	} {
		resp := traceUserCall(t, h, userTraceIntention("large", params))
		traceUserFails(t, resp, circulation.ValueCodeInvalid, circulation.ValueReasonPayloadTooLarge, field)
		if resp.Error.Details["max"] == nil {
			t.Fatalf("%s: details.max is missing: %#v", field, resp.Error.Details)
		}
	}
	if maxUserTextBytes != 8192 || maxReasonCodeBytes != 128 || maxTraceIDBytes != 128 {
		t.Fatalf("the documented bounds moved: %d %d %d", maxUserTextBytes, maxReasonCodeBytes, maxTraceIDBytes)
	}
	unknown := userTraceIntention("unknown", map[string]any{"user_text": "x"})
	unknown.To.Cap = "trace.other"
	traceUserFails(t, traceUserCall(t, h, unknown), circulation.ValueCodeNotFound, circulation.ValueReasonUnknownCap, "")
	time.Sleep(50 * time.Millisecond)
	if events := userEvents(t, h.dir); len(events) != 0 {
		t.Fatalf("a rejected call wrote an event: %#v", events)
	}
}

//brique:covers trace.user | code unavailable, reason busy, outcome not_run
func TestTraceUserContractAFullRingIsBusy(t *testing.T) {
	commCh := make(chan circulation.Message, 8)
	l := NewTraceLoop(ingestFrame(t.TempDir(), commCh), ingestCfg(map[string]any{configuration.KeyTraceRingCap: 1}))
	for i := 0; i < l.ring.capacity; i++ {
		if !l.ring.push(writerEvent(i)) {
			t.Fatal("the ring is full too early")
		}
	}
	held := l.ring.count
	l.handleUserTraceIntention(userTraceIntention("busy", map[string]any{"user_text": "note"}), true)
	out := recvTraceFamilyMsg(t, commCh, "busy answer")
	traceUserFails(t, out.Response, circulation.ValueCodeUnavailable, circulation.ValueReasonBusy, "")
	if circulation.OutcomeOf(out.Response) != circulation.ValueOutcomeNotRun || l.ring.count != held {
		t.Fatalf("a busy answer must leave the ring unchanged: %#v", out.Response)
	}
}
