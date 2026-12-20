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

package execution

import (
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

// Contract tests of the common guarantees (engine/README.md, "Engine capacity
// contract") for the user jobs of the execution family.

func executionTraceKinds(t *testing.T, ch <-chan circulation.Message, id, want string) []string {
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

func userJob(id string) circulation.Message {
	return circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: id,
		To:          circulation.Address{Context: "/ctx/a", Cap: "cap.nope", Type: circulation.ValueTypeUser},
		From:        circulation.Address{Context: "/ctx/caller"},
	}}
}

// EC-4 for the execution family: with every job slot taken, a user capacity is
// answered unavailable/busy, outcome not_run, and the trace records
// FamilySaturated.
//
//brique:covers EC-4
func TestExecutionCommonContractAFullFamilyRefusesWithoutRunning(t *testing.T) {
	l, commCh, traceCh := newExecutionLoopHarness(map[string]any{configuration.KeyExecMaxJobs: int64(1)})
	if !l.acquireJob() {
		t.Fatal("the slot must be free")
	}
	l.handleInboxMessageAuthorized(userJob("ec4-busy"))
	busy := recvExecMsg(t, commCh, "busy answer").Response
	if busy.IntentionID != "ec4-busy" || busy.Error == nil || busy.Error.Code != circulation.ValueCodeUnavailable ||
		busy.Error.Details[circulation.KeyReason] != circulation.ValueReasonBusy ||
		busy.Error.Details[circulation.KeyOutcome] != circulation.ValueOutcomeNotRun || busy.Error.Origin != circulation.ValueOriginExecution {
		t.Fatalf("busy answer: %#v", busy)
	}
	executionTraceKinds(t, traceCh, "ec4-busy", circulation.ValueTraceFamilySaturated)
	l.releaseJob()
}

// EC-6 and EC-7 for the execution family: a user job is traced FamilyEnter
// then FamilyExit, also when it panics, and the panic is answered
// internal/handler_panic.
//
//brique:covers EC-6
//brique:covers EC-7
func TestExecutionCommonContractACrashIsAnAnswerAndEveryJobIsTraced(t *testing.T) {
	l, commCh, traceCh := newExecutionLoopHarness(nil)
	l.handleInboxMessageAuthorized(userJob("ec7-job"))
	recvExecMsg(t, commCh, "job answer")
	if kinds := executionTraceKinds(t, traceCh, "ec7-job", circulation.ValueTraceFamilyExit); kinds[0] != circulation.ValueTraceFamilyEnter {
		t.Fatalf("a job is not traced FamilyEnter first: %v", kinds)
	}

	l, commCh, traceCh = newExecutionLoopHarness(panicTestEngineCfg())
	breakWrapperTable(l)
	crash := circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: "ec6-panic",
		To:          circulation.Address{Context: "@wrapper_w1:/x", Cap: "do.it", Type: circulation.ValueTypeUser},
		From:        circulation.Address{Context: "/ctx/other"},
	}}
	l.handleInboxMessageAuthorized(crash)
	answer := recvExecMsgT(t, commCh, "panic answer").Response
	if answer.IntentionID != "ec6-panic" || answer.Error == nil || answer.Error.Code != circulation.ValueCodeInternal ||
		answer.Error.Details[circulation.KeyReason] != "handler_panic" {
		t.Fatalf("panic answer: %#v", answer)
	}
	if kinds := executionTraceKinds(t, traceCh, "ec6-panic", circulation.ValueTraceFamilyExit); kinds[0] != circulation.ValueTraceFamilyEnter {
		t.Fatalf("a crashed job is not traced FamilyEnter first: %v", kinds)
	}
}

// EC-6 for a caller of another instance: the panic of its job is answered
// internal/handler_panic through its authenticated response, like a local one.
//
//brique:covers EC-6
func TestExecutionCommonContractAnExternalCrashIsAnsweredHandlerPanic(t *testing.T) {
	fixture := newExecutionExternalFixture(t)
	loop := fixture.loop()
	comm := make(chan junction.Delivery, 2)
	loop.frame.FamIn[shared.FamilyComm] = comm
	request := fixture.delivery(t, circulation.ValueTypeUser, "sample.echo")
	cleanup, err := loop.bindExternalRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	message, _ := request.Message()
	// The handler the job goroutine defers, run as a panic would run it.
	func() {
		defer shared.Recover(loop.answerPanic(message.Intention, request))
		panic("boom")
	}()
	select {
	case emitted := <-comm:
		answer, _ := emitted.Message()
		if _, signed := emitted.ExternalResponse(); !signed {
			t.Fatal("the crash answer did not carry the authenticated response permit")
		}
		problem := answer.Response.Error
		if problem == nil || problem.Code != circulation.ValueCodeInternal || problem.Details[circulation.KeyReason] != "handler_panic" {
			t.Fatalf("external crash answer: %#v", problem)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the external crash was not answered")
	}
}
