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

package junction_test

import (
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

func frameForTraceTest(enabled bool, level string, ch chan junction.Delivery) *junction.ContextRegistry {
	fam := junction.FamiliesInChanRegistry{}
	if ch != nil {
		fam[shared.FamilyTrace] = ch
	}
	return &junction.ContextRegistry{
		CtxId:        "/ctx/test",
		TraceEnabled: enabled,
		TraceLevel:   level,
		FamIn:        fam,
	}
}

func TestTraceGateEnabled_N1_TG_01_NilFrame(t *testing.T) {
	ok := junction.TraceGateEnabled(nil, circulation.TraceWire{TraceKind: circulation.ValueTraceCommIngress})
	if ok {
		t.Fatalf("expected false for nil frame")
	}
}

func TestTraceGateEnabled_N1_TG_02_Disabled(t *testing.T) {
	f := frameForTraceTest(false, configuration.ValueConfigTraceLevelNormal, nil)
	ok := junction.TraceGateEnabled(f, circulation.TraceWire{TraceKind: circulation.ValueTraceCommIngress})
	if ok {
		t.Fatalf("expected false when trace disabled")
	}
}

func TestTraceGateEnabled_N1_TG_03_StructuralLevelRejectsUserText(t *testing.T) {
	f := frameForTraceTest(true, configuration.ValueConfigTraceLevelMinimal, nil)
	ok := junction.TraceGateEnabled(f, circulation.TraceWire{TraceKind: configuration.ValueConfigTraceLevelUser})
	if ok {
		t.Fatalf("structural trace level must reject user text")
	}
}

func TestTraceGateEnabled_N1_TG_04_MinimalWhitelist(t *testing.T) {
	f := frameForTraceTest(true, configuration.ValueConfigTraceLevelMinimal, nil)
	ok := junction.TraceGateEnabled(f, circulation.TraceWire{TraceKind: circulation.ValueTraceCommIngress, MsgKind: circulation.ValueKindIntention})
	if !ok {
		t.Fatalf("expected true for minimal whitelisted kind")
	}
}

func TestTraceGateEnabled_N1_TG_05_MinimalRejectWithoutReason(t *testing.T) {
	f := frameForTraceTest(true, configuration.ValueConfigTraceLevelMinimal, nil)
	ok := junction.TraceGateEnabled(f, circulation.TraceWire{TraceKind: circulation.ValueTraceCommEgress, MsgKind: circulation.ValueKindResponse})
	if ok {
		t.Fatalf("expected false for non-whitelisted kind without reason")
	}
}

func TestTraceGateEnabled_N1_TG_06_StructuralLevelIgnoresReasonFallback(t *testing.T) {
	f := frameForTraceTest(true, configuration.ValueConfigTraceLevelMinimal, nil)
	ok := junction.TraceGateEnabled(f, circulation.TraceWire{
		TraceKind:  circulation.ValueTraceCommEgress,
		ReasonCode: "ERR",
	})
	if ok {
		t.Fatalf("reason-coded internals must not leak into a structural level")
	}
}

func TestTraceGateEnabled_N1_TG_07_DebugAcceptAll(t *testing.T) {
	f := frameForTraceTest(true, configuration.ValueConfigTraceLevelDebug, nil)
	ok := junction.TraceGateEnabled(f, circulation.TraceWire{TraceKind: "anything"})
	if !ok {
		t.Fatalf("expected true for debug level")
	}
}

func TestTraceGateEnabled_N1_TG_08_NormalWhitelist(t *testing.T) {
	f := frameForTraceTest(true, configuration.ValueConfigTraceLevelNormal, nil)
	ok := junction.TraceGateEnabled(f, circulation.TraceWire{TraceKind: circulation.ValueTraceCommEgress})
	if !ok {
		t.Fatalf("expected true for normal whitelisted kind")
	}
}

func TestTraceGateEnabled_N1_TG_09_EmptyLevelDefaultsToNormal(t *testing.T) {
	f := frameForTraceTest(true, "", nil)
	ok := junction.TraceGateEnabled(f, circulation.TraceWire{TraceKind: circulation.ValueTraceCommEgress})
	if !ok {
		t.Fatalf("expected true for empty level defaulting to normal")
	}
}

func TestTraceGateEnabled_N1_TG_10_UnknownLevelDefaultsToNormal(t *testing.T) {
	f := frameForTraceTest(true, "unknown", nil)
	ok := junction.TraceGateEnabled(f, circulation.TraceWire{TraceKind: circulation.ValueTraceCommEgress})
	if !ok {
		t.Fatalf("expected true for unknown level defaulting to normal")
	}
}

func TestTraceEmit_N1_TG_11_GateDenied(t *testing.T) {
	ch := make(chan junction.Delivery, 1)
	f := frameForTraceTest(false, configuration.ValueConfigTraceLevelNormal, ch)

	ok := junction.TraceEmit(f, circulation.TraceWire{TraceKind: circulation.ValueTraceCommIngress})
	if ok {
		t.Fatalf("expected false when gate denies")
	}
	if len(ch) != 0 {
		t.Fatalf("expected no emitted message when gate denies")
	}
}

func TestTraceEmit_N1_TG_12_MissingTraceChannel(t *testing.T) {
	f := frameForTraceTest(true, configuration.ValueConfigTraceLevelNormal, nil)
	ok := junction.TraceEmit(f, circulation.TraceWire{TraceKind: circulation.ValueTraceCommIngress})
	if ok {
		t.Fatalf("expected false when trace channel missing")
	}
}

func TestTraceEmit_N1_TG_13_SendSuccess(t *testing.T) {
	ch := make(chan junction.Delivery, 1)
	f := frameForTraceTest(true, configuration.ValueConfigTraceLevelNormal, ch)

	tw := circulation.TraceWire{
		Timestamp: "2026-03-07T12:00:00Z",
		TraceKind: circulation.ValueTraceCommIngress,
		MsgKind:   circulation.ValueKindIntention,
	}

	ok := junction.TraceEmit(f, tw)
	if !ok {
		t.Fatalf("expected true when send succeeds")
	}

	select {
	case delivery := <-ch:
		msg, valid := delivery.Message()
		if !valid {
			t.Fatalf("expected valid delivery")
		}
		if msg.Kind != circulation.ValueKindTrace {
			t.Fatalf("message kind = %q, want %q", msg.Kind, circulation.ValueKindTrace)
		}
		if msg.TS != tw.Timestamp {
			t.Fatalf("message ts = %q, want %q", msg.TS, tw.Timestamp)
		}
		if msg.Trace.ContextID != f.CtxId {
			t.Fatalf("trace context_id = %q, want %q", msg.Trace.ContextID, f.CtxId)
		}
		if msg.Trace.TraceKind != tw.TraceKind {
			t.Fatalf("trace kind = %q, want %q", msg.Trace.TraceKind, tw.TraceKind)
		}
	default:
		t.Fatalf("expected one emitted message")
	}
}

func TestTraceEmit_N1_TG_14_ChannelFullNonBlockingDrop(t *testing.T) {
	ch := make(chan junction.Delivery, 1)
	authority := junction.MustLocalAuthority("test")
	ch <- junction.MustLocalDelivery(authority, circulation.Message{Kind: circulation.ValueKindTrace})
	f := frameForTraceTest(true, configuration.ValueConfigTraceLevelNormal, ch)

	ok := junction.TraceEmit(f, circulation.TraceWire{TraceKind: circulation.ValueTraceCommIngress})
	if ok {
		t.Fatalf("expected false when channel is full")
	}
	if len(ch) != 1 {
		t.Fatalf("channel should remain full with one message")
	}
}

func TestTraceGateEnabled_LevelMatrix(t *testing.T) {
	tests := []struct {
		name  string
		level string
		tw    circulation.TraceWire
		want  bool
	}{
		{"intentions ingress intention", configuration.ValueConfigTraceLevelIntentions, circulation.TraceWire{TraceKind: circulation.ValueTraceCommIngress, MsgKind: circulation.ValueKindIntention}, true},
		{"intentions egress intention", configuration.ValueConfigTraceLevelIntentions, circulation.TraceWire{TraceKind: circulation.ValueTraceCommEgress, MsgKind: circulation.ValueKindIntention}, true},
		{"intentions response", configuration.ValueConfigTraceLevelIntentions, circulation.TraceWire{TraceKind: circulation.ValueTraceCommIngress, MsgKind: circulation.ValueKindResponse}, false},
		{"intentions anomaly", configuration.ValueConfigTraceLevelIntentions, circulation.TraceWire{TraceKind: circulation.ValueTraceFamilyError, ReasonCode: "boom"}, false},
		{"exchanges intention", configuration.ValueConfigTraceLevelExchanges, circulation.TraceWire{TraceKind: circulation.ValueTraceCommEgress, MsgKind: circulation.ValueKindIntention}, true},
		{"exchanges response", configuration.ValueConfigTraceLevelExchanges, circulation.TraceWire{TraceKind: circulation.ValueTraceCommIngress, MsgKind: circulation.ValueKindResponse}, true},
		{"exchanges family cycle", configuration.ValueConfigTraceLevelExchanges, circulation.TraceWire{TraceKind: circulation.ValueTraceFamilyEnter, MsgKind: circulation.ValueKindIntention}, false},
		{"normal family enter", configuration.ValueConfigTraceLevelNormal, circulation.TraceWire{TraceKind: circulation.ValueTraceFamilyEnter, MsgKind: circulation.ValueKindIntention}, true},
		{"normal saturation", configuration.ValueConfigTraceLevelNormal, circulation.TraceWire{TraceKind: circulation.ValueTraceFamilySaturated, MsgKind: circulation.ValueKindIntention}, true},
		{"normal anomaly", configuration.ValueConfigTraceLevelNormal, circulation.TraceWire{TraceKind: "custom", ReasonCode: "boom"}, true},
		{"normal wrapper internal", configuration.ValueConfigTraceLevelNormal, circulation.TraceWire{TraceKind: circulation.ValueTraceWrpStartBuilding}, false},
		{"debug wrapper internal", configuration.ValueConfigTraceLevelDebug, circulation.TraceWire{TraceKind: circulation.ValueTraceWrpStartBuilding}, true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			frame := frameForTraceTest(true, test.level, nil)
			if got := junction.TraceGateEnabled(frame, test.tw); got != test.want {
				t.Fatalf("TraceGateEnabled()=%v want %v for %#v", got, test.want, test.tw)
			}
		})
	}
}

func TestTraceEmit_PayloadPolicy(t *testing.T) {
	makeTrace := func() circulation.TraceWire {
		in := circulation.Intention{IntentionID: "i", Params: map[string]any{"secret": "value"}}
		return circulation.TraceWire{
			TraceKind:        circulation.ValueTraceCommIngress,
			MsgKind:          circulation.ValueKindIntention,
			IntentionId:      "i",
			Intention:        &in,
			MessageTruncated: true,
			MessageBytes:     42,
			MessageSHA256:    "digest",
			PayloadKeys:      []string{"secret"},
			UserText:         "sensitive detail",
		}
	}

	t.Run("redacted by default", func(t *testing.T) {
		ch := make(chan junction.Delivery, 1)
		frame := frameForTraceTest(true, configuration.ValueConfigTraceLevelIntentions, ch)
		if !junction.TraceEmit(frame, makeTrace()) {
			t.Fatal("trace should be emitted")
		}
		got := recvTraceDelivery(t, ch)
		if got.Intention != nil || got.Response != nil || got.UserText != "" || got.MessageBytes != 0 || got.MessageSHA256 != "" || len(got.PayloadKeys) != 0 || got.MessageTruncated {
			t.Fatalf("payload fields survived redaction: %#v", got)
		}
		if got.IntentionId != "i" || got.MsgKind != circulation.ValueKindIntention {
			t.Fatalf("structural metadata was lost: %#v", got)
		}
	})

	t.Run("explicitly retained", func(t *testing.T) {
		ch := make(chan junction.Delivery, 1)
		frame := frameForTraceTest(true, configuration.ValueConfigTraceLevelIntentions, ch)
		frame.TracePayloads = true
		if !junction.TraceEmit(frame, makeTrace()) {
			t.Fatal("trace should be emitted")
		}
		got := recvTraceDelivery(t, ch)
		if got.Intention == nil || got.UserText == "" || got.MessageSHA256 == "" || len(got.PayloadKeys) == 0 {
			t.Fatalf("explicit payload fields were removed: %#v", got)
		}
	})
}

func recvTraceDelivery(t *testing.T, ch chan junction.Delivery) circulation.TraceWire {
	t.Helper()
	d := <-ch
	msg, ok := d.Message()
	if !ok {
		t.Fatal("invalid trace delivery")
	}
	return msg.Trace
}

func TestTraceEmit_N1_TG_15_NilFramePanics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("expected panic for nil frame")
		}
	}()

	_ = junction.TraceEmit(nil, circulation.TraceWire{TraceKind: circulation.ValueTraceCommIngress})
}
