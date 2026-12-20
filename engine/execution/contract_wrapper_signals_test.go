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

// Contract tests of the internal wrapper signals wrapper_ready, wrapper_failed
// and wrapper_stop (engine/execution/capacity/wrapper_*.json).

import (
	"errors"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
)

// signalWorld is an execution loop with one wrapper "w1" in the given state
// and a Comm channel that must stay silent: the signals are one-way.
func signalWorld(t *testing.T, proc junction.WrapperProcState) (*ExecutionLoop, *junction.WrapperState, chan circulation.Message, chan circulation.Message) {
	t.Helper()
	l, commCh, traceCh := newExecutionLoopHarness(map[string]any{configuration.KeyWrappers: []any{
		map[string]any{configuration.KeyWrpName: "w1", configuration.KeyWrpMode: configuration.ValueConfigStyleInterpreted},
	}})
	st := l.frame.Wrappers["w1"]
	st.Lock()
	st.ProcState = proc
	st.SetReadyCh()
	st.Unlock()
	return l, st, commCh, traceCh
}

func signal(from, capacity string, params map[string]any) circulation.Intention {
	return circulation.Intention{
		IntentionID: "signal-" + capacity, Params: params,
		From:        circulation.Address{Context: circulation.ContextID(from), Type: circulation.ValueTypeExecution},
		To:          circulation.Address{Context: "/ctx/a", Type: circulation.ValueTypeExecution, Cap: capacity},
		Correlation: &circulation.Correlation{},
	}
}

func silent(t *testing.T, commCh chan circulation.Message, what string) {
	t.Helper()
	select {
	case msg := <-commCh:
		t.Fatalf("%s answered: %#v", what, msg)
	case <-time.After(30 * time.Millisecond):
	}
}

type wrapperSnapshot struct {
	proc    junction.WrapperProcState
	ready   bool
	readyAt time.Time
	err     error
	waiter  chan struct{}
}

func snapshotOf(st *junction.WrapperState) wrapperSnapshot {
	st.Lock()
	defer st.Unlock()
	return wrapperSnapshot{st.ProcState, st.Ready, st.ReadyAt, st.ReadyErr, st.GetReadyCh()}
}

func released(waiter chan struct{}) bool {
	select {
	case <-waiter:
		return true
	default:
		return false
	}
}

//brique:covers wrapper_ready | wrapper_ready is an internal one-way execution signal and does not emit a response payload.
//brique:covers wrapper_ready | The target wrapper is resolved from the originating wrapper transport context, not from params.
//brique:covers wrapper_ready | The ready transition only applies when the wrapper runtime is starting or running
//brique:covers wrapper_ready | When the signal is accepted, the wrapper runtime is marked ready, ReadyAt is stamped, and any readiness waiter is released.
//brique:covers wrapper_ready | A wrapper-ready trace event may be emitted when the readiness waiter is released.
//brique:covers wrapper_ready | Signals from contexts that do not resolve to a known wrapper are ignored
//brique:covers wrapper_ready | Missing execution frame or wrapper registry prevents state mutation
func TestWrapperReadySignalContract(t *testing.T) {
	for _, proc := range []junction.WrapperProcState{junction.ProcStarting, junction.ProcRunning} {
		l, st, commCh, traceCh := signalWorld(t, proc)
		waiter := st.GetReadyCh()
		// params never choose the wrapper: only the transport does.
		l.handleExecutionIntention(signal("/ctx/a/w1", execCapWrapperReady, map[string]any{"name": "w1"}))
		l.handleExecutionIntention(signal("@wrapper_ghost:/ctx/a", execCapWrapperReady, nil))
		if got := snapshotOf(st); got.ready || released(waiter) {
			t.Fatalf("%s: a signal that is not w1's transport changed w1", proc)
		}
		l.handleExecutionIntention(signal("@wrapper_w1:/ctx/a", execCapWrapperReady, nil))
		got := snapshotOf(st)
		if !got.ready || got.readyAt.IsZero() || !released(waiter) || got.waiter != nil {
			t.Fatalf("%s: ready transition: %+v", proc, got)
		}
		select {
		case m := <-traceCh:
			if m.Trace.TraceKind != circulation.ValueTraceWrapperReady {
				t.Fatalf("trace: %#v", m.Trace)
			}
		case <-time.After(time.Second):
			t.Fatal("no wrapper-ready trace")
		}
		silent(t, commCh, "wrapper_ready")

		// A second ready signal changes nothing.
		l.handleExecutionIntention(signal("@wrapper_w1:/ctx/a", execCapWrapperReady, nil))
		if again := snapshotOf(st); again.readyAt != got.readyAt {
			t.Fatal("an already ready wrapper was stamped again")
		}
	}
	for name, prepare := range map[string]func(*junction.WrapperState){
		"exited":       func(st *junction.WrapperState) { st.ProcState = junction.ProcExited },
		"stopping":     func(st *junction.WrapperState) { st.ProcState = junction.ProcStopping },
		"failed ready": func(st *junction.WrapperState) { st.ReadyErr = errors.New("boom") },
	} {
		l, st, commCh, _ := signalWorld(t, junction.ProcStarting)
		st.Lock()
		prepare(st)
		st.Unlock()
		before := snapshotOf(st)
		l.handleExecutionIntention(signal("@wrapper_w1:/ctx/a", execCapWrapperReady, nil))
		if after := snapshotOf(st); after != before {
			t.Fatalf("%s: the ready signal applied: %+v", name, after)
		}
		silent(t, commCh, "wrapper_ready")
	}
	(&ExecutionLoop{}).execWrapperReady(signal("@wrapper_w1:/ctx/a", execCapWrapperReady, nil))
	(&ExecutionLoop{frame: &junction.ContextRegistry{}}).execWrapperReady(signal("@wrapper_w1:/ctx/a", execCapWrapperReady, nil))
}

//brique:covers wrapper_failed | wrapper_failed is an internal one-way execution signal and does not emit a response payload.
//brique:covers wrapper_failed | The target wrapper is resolved from the originating wrapper transport context, not from params.
//brique:covers wrapper_failed | Once a readiness error is recorded for the wrapper runtime, subsequent failure signals do not replace it.
//brique:covers wrapper_failed | When the signal is accepted, the wrapper runtime records a readiness error message and any readiness waiter is released.
//brique:covers wrapper_failed | error_text takes precedence over message when both are supplied.
//brique:covers wrapper_failed | Signals from contexts that do not resolve to a known wrapper are ignored
//brique:covers wrapper_failed | Missing execution frame or wrapper registry prevents state mutation
func TestWrapperFailedSignalContract(t *testing.T) {
	for _, tc := range []struct {
		params map[string]any
		want   string
	}{
		{map[string]any{circulation.KeyErrorText: "boom", circulation.KeyMessage: "secondary"}, "boom"},
		{map[string]any{circulation.KeyMessage: "secondary"}, "secondary"},
		{map[string]any{circulation.KeyErrorText: "", circulation.KeyMessage: ""}, "wrapper failed"},
		{nil, "wrapper failed"},
	} {
		l, st, commCh, _ := signalWorld(t, junction.ProcStarting)
		waiter := st.GetReadyCh()
		l.handleExecutionIntention(signal("/ctx/a/w1", execCapWrapperFailed, map[string]any{"name": "w1", circulation.KeyErrorText: "not me"}))
		l.handleExecutionIntention(signal("@wrapper_ghost:/ctx/a", execCapWrapperFailed, tc.params))
		if snapshotOf(st).err != nil || released(waiter) {
			t.Fatal("a signal that is not w1's transport failed w1")
		}
		l.handleExecutionIntention(signal("@wrapper_w1:/ctx/a", execCapWrapperFailed, tc.params))
		got := snapshotOf(st)
		if got.err == nil || got.err.Error() != tc.want || !released(waiter) || got.waiter != nil {
			t.Fatalf("%v: %+v", tc.params, got)
		}
		l.handleExecutionIntention(signal("@wrapper_w1:/ctx/a", execCapWrapperFailed, map[string]any{circulation.KeyErrorText: "later"}))
		if snapshotOf(st).err.Error() != tc.want {
			t.Fatal("a later failure replaced the first")
		}
		silent(t, commCh, "wrapper_failed")
	}
	(&ExecutionLoop{}).execWrapperFailed(signal("@wrapper_w1:/ctx/a", execCapWrapperFailed, nil))
	(&ExecutionLoop{frame: &junction.ContextRegistry{}}).execWrapperFailed(signal("@wrapper_w1:/ctx/a", execCapWrapperFailed, nil))
}

//brique:covers wrapper_stop | wrapper_stop is an internal one-way execution signal and does not emit a response payload.
//brique:covers wrapper_stop | The current implementation intentionally treats wrapper_stop acknowledgements as no-ops inside Execution.
//brique:covers wrapper_stop | Process-level stop enforcement is owned by lower runtime layers, not by this handler.
//brique:covers wrapper_stop | Successful handling consists of accepting the reserved signal without mutating wrapper runtime state.
//brique:covers wrapper_stop | The absence of state mutation is part of the current contract.
//brique:covers wrapper_stop | wrapper_stop has no parameter-level failure contract
//brique:covers wrapper_stop | Unknown or malformed internal callers simply result in no observable runtime mutation.
func TestWrapperStopSignalContract(t *testing.T) {
	l, st, commCh, _ := signalWorld(t, junction.ProcRunning)
	st.Lock()
	st.Ready, st.ReadyAt, st.PID = true, time.Now(), 4242
	st.Unlock()
	before := snapshotOf(st)
	for _, in := range []circulation.Intention{
		signal("@wrapper_w1:/ctx/a", execCapWrapperStop, nil),
		signal("@wrapper_w1:/ctx/a", execCapWrapperStop, map[string]any{"name": "w1", "force": true}),
		signal("/ctx/elsewhere", execCapWrapperStop, map[string]any{"x": []any{1}}),
		{},
	} {
		in.To.Cap = execCapWrapperStop
		l.handleExecutionIntention(in)
	}
	st.Lock()
	pid := st.PID
	st.Unlock()
	if after := snapshotOf(st); after != before || pid != 4242 {
		t.Fatalf("wrapper_stop changed the runtime: %+v", after)
	}
	silent(t, commCh, "wrapper_stop")
}
