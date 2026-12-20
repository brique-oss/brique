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

package reflexive

import (
	"sync/atomic"
	"testing"
	"time"

	"brique_engine/engine/circulation"
)

// Contract tests of the common guarantees (engine/README.md, "Engine capacity
// contract") for the reflexive family.

// reflexiveTraceKinds collects the trace kinds recorded for one intention until
// want is seen or the wait ends.
func reflexiveTraceKinds(t *testing.T, ch <-chan circulation.Message, id, want string) []string {
	t.Helper()
	kinds := []string{}
	deadline := time.After(time.Second)
	for {
		select {
		case m := <-ch:
			if m.Kind == circulation.ValueKindTrace && m.Trace.IntentionId == id {
				kinds = append(kinds, m.Trace.TraceKind)
				if m.Trace.TraceKind == want {
					return kinds
				}
			}
		case <-deadline:
			t.Fatalf("%s: no %s trace, got %v", id, want, kinds)
			return kinds
		}
	}
}

// EC-4: with every job slot taken, the call is answered unavailable/busy,
// outcome not_run, the capacity does not run and the trace records
// FamilySaturated.
//
//brique:covers EC-4
func TestReflexiveCommonContractAFullFamilyRefusesWithoutRunning(t *testing.T) {
	h := newReflexiveFamilyN2Harness(t)
	var runs atomic.Int32
	blocked := make(chan struct{})
	release := make(chan struct{})
	h.loop.testCapTable()["cap_common_block"] = func(loop *ReflexiveLoop, in circulation.Message) {
		if runs.Add(1) == 1 {
			close(blocked)
		}
		<-release
		loop.emitResponseOK(in.Intention, map[string]any{})
	}
	h.loop.handlerSlots = make(chan struct{}, 1)
	h.loop.deliveryIn <- localTestDelivery(mkReflexiveIntention("ec4-1", "cap_common_block"))
	<-blocked
	h.loop.deliveryIn <- localTestDelivery(mkReflexiveIntention("ec4-2", "cap_common_block"))

	busy := recvReflexiveFamilyMsg(t, h.commCh, "busy answer").Response
	if busy.IntentionID != "ec4-2" || busy.Error == nil || busy.Error.Code != circulation.ValueCodeUnavailable ||
		busy.Error.Details[circulation.KeyReason] != circulation.ValueReasonBusy ||
		busy.Error.Details[circulation.KeyOutcome] != circulation.ValueOutcomeNotRun || busy.Error.Origin != circulation.ValueOriginReflexive {
		t.Fatalf("busy answer: %#v", busy)
	}
	reflexiveTraceKinds(t, h.traceCh, "ec4-2", circulation.ValueTraceFamilySaturated)
	close(release)
	recvReflexiveFamilyMsg(t, h.commCh, "first job answer")
	if runs.Load() != 1 {
		t.Fatalf("the refused call ran: %d runs", runs.Load())
	}
}

// EC-6 and EC-7: a panic is answered internal/handler_panic, the family goes
// on, and the job is traced FamilyEnter then FamilyExit like any other.
//
//brique:covers EC-6
//brique:covers EC-7
func TestReflexiveCommonContractACrashIsAnAnswerAndEveryJobIsTraced(t *testing.T) {
	h := newReflexiveFamilyN2Harness(t)
	h.loop.testCapTable()["cap_common_panic"] = func(*ReflexiveLoop, circulation.Message) { panic("boom") }
	h.loop.testCapTable()["cap_common_ok"] = func(loop *ReflexiveLoop, in circulation.Message) {
		loop.emitResponseOK(in.Intention, map[string]any{})
	}

	h.loop.deliveryIn <- localTestDelivery(mkReflexiveIntention("ec6-panic", "cap_common_panic"))
	answer := recvReflexiveFamilyMsg(t, h.commCh, "panic answer").Response
	if answer.IntentionID != "ec6-panic" || answer.Error == nil || answer.Error.Code != circulation.ValueCodeInternal ||
		answer.Error.Details[circulation.KeyReason] != "handler_panic" || answer.Error.Origin != circulation.ValueOriginReflexive {
		t.Fatalf("panic answer: %#v", answer)
	}
	if kinds := reflexiveTraceKinds(t, h.traceCh, "ec6-panic", circulation.ValueTraceFamilyExit); kinds[0] != circulation.ValueTraceFamilyEnter {
		t.Fatalf("a crashed job is not traced FamilyEnter first: %v", kinds)
	}

	h.loop.deliveryIn <- localTestDelivery(mkReflexiveIntention("ec7-ok", "cap_common_ok"))
	if next := recvReflexiveFamilyMsg(t, h.commCh, "answer after the panic").Response; next.IntentionID != "ec7-ok" || next.Status != circulation.ValueStatusOK {
		t.Fatalf("the family did not go on: %#v", next)
	}
	if kinds := reflexiveTraceKinds(t, h.traceCh, "ec7-ok", circulation.ValueTraceFamilyExit); kinds[0] != circulation.ValueTraceFamilyEnter {
		t.Fatalf("a job is not traced FamilyEnter first: %v", kinds)
	}
}

// EC-8: an Intention that reaches the family after it began to stop is not
// answered and does not run.
//
//brique:covers EC-8
func TestReflexiveCommonContractAStoppedFamilyDoesNotAnswer(t *testing.T) {
	h := newReflexiveFamilyN2Harness(t)
	var runs atomic.Int32
	h.loop.testCapTable()["cap_common_ok"] = func(loop *ReflexiveLoop, in circulation.Message) {
		runs.Add(1)
		loop.emitResponseOK(in.Intention, map[string]any{})
	}
	h.loop.Stop()
	select {
	case h.loop.deliveryIn <- localTestDelivery(mkReflexiveIntention("ec8-late", "cap_common_ok")):
	default:
	}
	noReflexiveFamilyMsg(t, h.commCh, "an answer after stop")
	if runs.Load() != 0 {
		t.Fatal("a capacity ran after the family stopped")
	}
}
