//go:build !windows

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

// Contract tests of wrapper.start, wrapper.stop and wrapper.restart
// (engine/execution/capacity/wrapper.*.json), with real processes.

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
)

type wrapperWorld struct {
	t      *testing.T
	loop   *ExecutionLoop
	comm   chan circulation.Message
	seq    int
	stoppd bool
}

// newWrapperWorld runs an execution loop whose wrappers are the given
// declarations; each wrapper gets its code directory.
func newWrapperWorld(t *testing.T, wrappers ...map[string]any) *wrapperWorld {
	t.Helper()
	declared := make([]any, 0, len(wrappers))
	for _, w := range wrappers {
		declared = append(declared, w)
	}
	l, commCh, traceCh := newExecutionLoopHarness(map[string]any{configuration.KeyWrappers: declared})
	l.frame.ContextDir = t.TempDir()
	for _, w := range wrappers {
		if err := os.MkdirAll(filepath.Join(l.frame.ContextDir, "code", w[configuration.KeyWrpName].(string)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	go func() {
		for range traceCh {
		}
	}()
	w := &wrapperWorld{t: t, loop: l, comm: commCh}
	t.Cleanup(func() {
		for name := range l.frame.Wrappers {
			l.killWrapperProc(name, w.pid(name))
		}
		if !w.stoppd {
			l.Stop()
		}
	})
	return w
}

func sleeper(name string, extra map[string]any) map[string]any {
	out := map[string]any{configuration.KeyWrpName: name, configuration.KeyWrpMode: configuration.ValueConfigStyleInterpreted,
		configuration.KeyWrpStopTO: 100, configuration.KeyWrpRun: map[string]any{configuration.KeyWrpCmd: []any{"sleep", "30"}}}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func (w *wrapperWorld) send(capacity string, params map[string]any) string {
	w.seq++
	id := capacity + "-" + string(rune('a'+w.seq%26)) + time.Now().Format("150405.000000")
	w.loop.handleExecutionIntention(circulation.Intention{
		IntentionID: id, AwaitResponse: true, Params: params, Correlation: &circulation.Correlation{},
		To:   circulation.Address{Context: "/ctx/a", Type: circulation.ValueTypeExecution, Cap: capacity},
		From: circulation.Address{Context: "/ctx/caller", Type: circulation.ValueTypeUser},
	})
	return id
}

// answer returns the final answer of id, and how many running answers came first.
func (w *wrapperWorld) answer(id string, within time.Duration) (circulation.Response, int) {
	w.t.Helper()
	running := 0
	deadline := time.After(within)
	for {
		select {
		case msg := <-w.comm:
			if msg.Kind != circulation.ValueKindResponse || msg.Response.IntentionID != id {
				continue
			}
			if msg.Response.Status == circulation.ValueStatusRunning {
				running++
				continue
			}
			return msg.Response, running
		case <-deadline:
			w.t.Fatalf("no final answer to %s", id)
			return circulation.Response{}, running
		}
	}
}

func (w *wrapperWorld) noAnswer(id string, within time.Duration) {
	w.t.Helper()
	deadline := time.After(within)
	for {
		select {
		case msg := <-w.comm:
			if msg.Kind == circulation.ValueKindResponse && msg.Response.IntentionID == id && msg.Response.Status != circulation.ValueStatusRunning {
				w.t.Fatalf("%s was answered: %#v", id, msg.Response)
			}
		case <-deadline:
			return
		}
	}
}

func wantOK(t *testing.T, resp circulation.Response) {
	t.Helper()
	if resp.Status != circulation.ValueStatusOK || resp.Error != nil || resp.Payload == nil || len(resp.Payload) != 0 {
		t.Fatalf("expected ok with an empty payload: %#v", resp)
	}
}

func wantError(t *testing.T, resp circulation.Response, code, reason string, notRun bool) {
	t.Helper()
	if resp.Status != circulation.ValueStatusError || resp.Error == nil || resp.Error.Code != code ||
		resp.Error.Origin != circulation.ValueOriginExecution || resp.Error.Details[circulation.KeyReason] != reason {
		t.Fatalf("expected %s/%s, got %#v", code, reason, resp.Error)
	}
	if notRun && circulation.OutcomeOf(resp) != circulation.ValueOutcomeNotRun {
		t.Fatalf("expected outcome not_run: %#v", resp.Error.Details)
	}
}

func (w *wrapperWorld) pid(name string) int {
	st, ok := w.loop.frame.Wrappers[name]
	if !ok {
		return 0
	}
	st.Lock()
	defer st.Unlock()
	return st.PID
}

func (w *wrapperWorld) proc(name string) junction.WrapperProcState {
	st := w.loop.frame.Wrappers[name]
	st.Lock()
	defer st.Unlock()
	return st.ProcState
}

// readyWhenStarted sends wrapper_ready from the transport of name once its process runs.
func (w *wrapperWorld) readyWhenStarted(name string) {
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if w.pid(name) > 0 {
				w.loop.handleExecutionIntention(signal("@wrapper_"+name+":/ctx/a", execCapWrapperReady, nil))
				st := w.loop.frame.Wrappers[name]
				st.Lock()
				ready := st.Ready
				st.Unlock()
				if ready {
					return
				}
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
}

func alive(pid int) bool {
	return pid > 0 && syscall.Kill(pid, 0) == nil
}

//brique:covers wrapper.start | params.name must name a wrapper declared in the addressed context's OWN engine_config.execution.wrappers
//brique:covers wrapper.restart | params.name must name a wrapper declared in the addressed context's OWN engine_config.execution.wrappers
//brique:covers wrapper.stop | params.name must name a wrapper declared in the addressed context's OWN engine_config.execution.wrappers
//brique:covers wrapper.start | code invalid, reason missing_wrapper_name
//brique:covers wrapper.restart | code invalid, reason missing_wrapper_name
//brique:covers wrapper.stop | code invalid, reason missing_wrapper_name
//brique:covers wrapper.start | code configuration, reason wrapper_not_configured
//brique:covers wrapper.restart | code configuration, reason wrapper_not_configured
//brique:covers wrapper.stop | code configuration, reason wrapper_not_configured
func TestWrapperControlContractRejectsUnknownAndUnnamedWrappers(t *testing.T) {
	w := newWrapperWorld(t, sleeper("w1", nil), sleeper("odd", map[string]any{configuration.KeyWrpMode: "telepathic"}))
	for _, capacity := range []string{execCapWrapperStart, execCapWrapperRestart, execCapWrapperStopCmd} {
		for _, params := range []map[string]any{nil, {}, {"name": ""}, {"name": 3}} {
			resp, _ := w.answer(w.send(capacity, params), 2*time.Second)
			wantError(t, resp, circulation.ValueCodeInvalid, "missing_wrapper_name", false)
		}
		// Declared elsewhere (a parent, a sibling) is not declared here.
		resp, _ := w.answer(w.send(capacity, map[string]any{"name": "parent_wrapper"}), 2*time.Second)
		wantError(t, resp, circulation.ValueCodeConfiguration, circulation.ValueReasonWrapperNotConfigured, false)
	}
	for _, capacity := range []string{execCapWrapperStart, execCapWrapperRestart} {
		resp, _ := w.answer(w.send(capacity, map[string]any{"name": "odd"}), 2*time.Second)
		wantError(t, resp, circulation.ValueCodeConfiguration, circulation.ValueReasonWrapperNotConfigured, false)
	}
	// A declared wrapper without runtime state cannot be stopped either.
	delete(w.loop.frame.Wrappers, "w1")
	resp, _ := w.answer(w.send(execCapWrapperStopCmd, map[string]any{"name": "w1"}), 2*time.Second)
	wantError(t, resp, circulation.ValueCodeConfiguration, circulation.ValueReasonWrapperNotConfigured, false)
}

//brique:covers wrapper.start | The handler runs in its own goroutine
//brique:covers wrapper.restart | The handler runs in its own goroutine
//brique:covers wrapper.stop | The handler runs in its own goroutine
//brique:covers wrapper.start | A wrapper that is running, ready and whose sources have not changed is not started again
//brique:covers wrapper.start | Emits an OK response with empty payload once the wrapper is running and ready.
//brique:covers wrapper.start | While building or starting, a caller that awaits the answer receives a running response every 3 s.
//brique:covers wrapper.start | code refused, reason wrapper_readiness_timeout, outcome not_run
//brique:covers wrapper.start | code refused, reason wrapper_already_failed_to_be_ready, outcome not_run
//brique:covers wrapper.start | A wrapper whose readiness already failed is not started again on each call
func TestWrapperStartContract(t *testing.T) {
	if heartbeatPeriod != 3*time.Second {
		t.Fatalf("the documented running period is 3 s, not %v", heartbeatPeriod)
	}
	previous := heartbeatPeriod
	heartbeatPeriod = 40 * time.Millisecond
	t.Cleanup(func() { heartbeatPeriod = previous })

	w := newWrapperWorld(t, sleeper("w1", nil), sleeper("slow", map[string]any{configuration.KeyWrpReadyTO: 300}))

	// The inbox is not held while a start waits for readiness.
	began := time.Now()
	id := w.send(execCapWrapperStart, map[string]any{"name": "w1"})
	if time.Since(began) > 100*time.Millisecond {
		t.Fatal("wrapper.start blocked the execution inbox")
	}
	w.readyWhenStarted("w1")
	resp, running := w.answer(id, 5*time.Second)
	wantOK(t, resp)
	first := w.pid("w1")
	if !alive(first) || w.proc("w1") != junction.ProcRunning {
		t.Fatalf("the wrapper is not running: pid=%d state=%s", first, w.proc("w1"))
	}
	_ = running

	// Running, ready, unchanged: answered at once, same process.
	began = time.Now()
	resp, running = w.answer(w.send(execCapWrapperStart, map[string]any{"name": "w1"}), 2*time.Second)
	wantOK(t, resp)
	if w.pid("w1") != first || running != 0 || time.Since(began) > time.Second {
		t.Fatalf("a ready wrapper was started again: pid %d -> %d, %d running answers", first, w.pid("w1"), running)
	}

	// No wrapper_ready within ready_timeout_ms: refused, with running answers meanwhile.
	resp, running = w.answer(w.send(execCapWrapperStart, map[string]any{"name": "slow"}), 5*time.Second)
	wantError(t, resp, circulation.ValueCodeRefused, circulation.ValueReasonWrapperTimeout, true)
	if running == 0 {
		t.Fatal("no running answer while the wrapper was starting")
	}
	// The failure holds until it is due again.
	resp, _ = w.answer(w.send(execCapWrapperStart, map[string]any{"name": "slow"}), 2*time.Second)
	wantError(t, resp, circulation.ValueCodeRefused, circulation.ValueReasonWrapperFailedReady, true)
	if readinessRetryAfter != 5*time.Second {
		t.Fatalf("the documented retry delay is 5 s, not %v", readinessRetryAfter)
	}
}

//brique:covers wrapper.start | code refused, reason wrapper_failed_to_be_built or wrapper_failed_to_be_run, outcome not_run
//brique:covers wrapper.restart | code refused, reason wrapper_failed_to_be_built or wrapper_failed_to_be_run, outcome not_run
func TestWrapperStartAndRestartContractRefuseABuildOrRunFailure(t *testing.T) {
	w := newWrapperWorld(t,
		sleeper("norun", map[string]any{configuration.KeyWrpRun: map[string]any{configuration.KeyWrpCmd: []any{"/nonexistent/brique-wrapper"}}}),
		map[string]any{configuration.KeyWrpName: "nobuild", configuration.KeyWrpMode: configuration.ValueConfigStyleCompiled,
			configuration.KeyWrpBuild: map[string]any{configuration.KeyWrpCmd: []any{"false"}},
			configuration.KeyWrpRun:   map[string]any{configuration.KeyWrpCmd: []any{"sleep", "30"}}},
	)
	if err := os.WriteFile(filepath.Join(w.loop.frame.ContextDir, "code", "nobuild", "main.c"), []byte("int main(){}"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, capacity := range []string{execCapWrapperStart, execCapWrapperRestart} {
		for name, reason := range map[string]string{"norun": circulation.ValueReasonWrapperRunFailed, "nobuild": circulation.ValueReasonWrapperBuildFailed} {
			st := w.loop.frame.Wrappers[name]
			st.Lock()
			st.ReadyErr, st.ReadyFailedAt = nil, time.Time{}
			st.Unlock()
			resp, _ := w.answer(w.send(capacity, map[string]any{"name": name}), 10*time.Second)
			wantError(t, resp, circulation.ValueCodeRefused, reason, true)
			if w.pid(name) != 0 && alive(w.pid(name)) {
				t.Fatalf("%s %s left a process", capacity, name)
			}
		}
	}
}

//brique:covers wrapper.start | code refused, reason context_stopped, outcome not_run
//brique:covers wrapper.restart | code refused, reason context_stopped, outcome not_run
//brique:covers wrapper.start | While building or starting, a caller that awaits the answer receives a running response every 3 s.
//brique:covers wrapper.restart | While building or starting, a caller that awaits the answer receives a running response every 3 s.
func TestWrapperStartAndRestartContractAStoppedContextEndsTheWait(t *testing.T) {
	for _, capacity := range []string{execCapWrapperStart, execCapWrapperRestart} {
		w := newWrapperWorld(t, sleeper("w1", map[string]any{configuration.KeyWrpReadyTO: 0}))
		id := w.send(capacity, map[string]any{"name": "w1"})
		w.noAnswer(id, 400*time.Millisecond) // no end of its own
		w.stoppd = true
		go w.loop.Stop()
		resp, _ := w.answer(id, 5*time.Second)
		wantError(t, resp, circulation.ValueCodeRefused, circulation.ValueReasonContextStopped, true)
	}
}

//brique:covers wrapper.stop | Stop is best effort
//brique:covers wrapper.stop | The answer does not wait for the process to exit.
//brique:covers wrapper.stop | Emits an OK response with empty payload once the stop signal is sent, including for a wrapper that has no running process.
func TestWrapperStopContract(t *testing.T) {
	w := newWrapperWorld(t, sleeper("w1", map[string]any{configuration.KeyWrpStopTO: 600}), sleeper("idle", nil))
	w.readyWhenStarted("w1")
	resp, _ := w.answer(w.send(execCapWrapperStart, map[string]any{"name": "w1"}), 5*time.Second)
	wantOK(t, resp)
	pid := w.pid("w1")

	id := w.send(execCapWrapperStopCmd, map[string]any{"name": "w1"})
	var gotSignal bool
	deadline := time.After(2 * time.Second)
	for !gotSignal {
		select {
		case msg := <-w.comm:
			if msg.Kind == circulation.ValueKindIntention && msg.Intention.To.Cap == execCapWrapperStop &&
				msg.Intention.To.Context == "@wrapper_w1:/" {
				gotSignal = true
			}
			if msg.Kind == circulation.ValueKindResponse && msg.Response.IntentionID == id {
				wantOK(t, msg.Response)
				if !alive(pid) || w.proc("w1") != junction.ProcStopping {
					t.Fatalf("the answer waited for the exit, or the wrapper is not stopping: alive=%v state=%s", alive(pid), w.proc("w1"))
				}
				id = ""
			}
		case <-deadline:
			t.Fatal("no wrapper_stop signal to the transport")
		}
	}
	if id != "" {
		resp, _ := w.answer(id, 2*time.Second)
		wantOK(t, resp)
	}
	// The process that ignores the signal is killed after its grace.
	for end := time.Now().Add(3 * time.Second); alive(pid); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the wrapper process was not killed after its grace")
		}
	}

	// A wrapper with no process: ok, and its state stays as it was.
	before := w.proc("idle")
	resp, _ = w.answer(w.send(execCapWrapperStopCmd, map[string]any{"name": "idle"}), 2*time.Second)
	wantOK(t, resp)
	if after := w.proc("idle"); after != before {
		t.Fatalf("a wrapper without process became %s (was %s)", after, before)
	}
}

//brique:covers wrapper.restart | Stop is performed first, as wrapper.stop; start is attempted once the process has exited or after its stop grace
//brique:covers wrapper.restart | Emits an OK response with empty payload once the wrapper is running and ready after the restart.
//brique:covers wrapper.restart | While building or starting, a caller that awaits the answer receives a running response every 3 s.
func TestWrapperRestartContract(t *testing.T) {
	previous := heartbeatPeriod
	heartbeatPeriod = 20 * time.Millisecond
	t.Cleanup(func() { heartbeatPeriod = previous })

	w := newWrapperWorld(t, sleeper("w1", map[string]any{configuration.KeyWrpStopTO: 300}))
	w.readyWhenStarted("w1")
	resp, _ := w.answer(w.send(execCapWrapperStart, map[string]any{"name": "w1"}), 5*time.Second)
	wantOK(t, resp)
	old := w.pid("w1")

	began := time.Now()
	id := w.send(execCapWrapperRestart, map[string]any{"name": "w1"})
	// The old process ignores wrapper_stop: the start waits for its grace, then a new process is ready.
	go func() {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if p := w.pid("w1"); p > 0 && p != old {
				time.Sleep(100 * time.Millisecond) // still starting: the caller hears running meanwhile
				w.readyWhenStarted("w1")
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	resp, running := w.answer(id, 5*time.Second)
	wantOK(t, resp)
	if fresh := w.pid("w1"); fresh == old || !alive(fresh) || alive(old) {
		t.Fatalf("restart did not replace the process: old=%d alive=%v new=%d", old, alive(old), fresh)
	}
	if time.Since(began) < 300*time.Millisecond {
		t.Fatal("the start did not wait for the stop grace of the old process")
	}
	if running == 0 {
		t.Fatal("no running answer during the restart")
	}
}

//brique:covers wrapper.restart | If the engine stops during the wait for the old process, the call is not answered.
func TestWrapperRestartContractIsNotAnsweredWhenTheEngineStopsDuringTheStop(t *testing.T) {
	w := newWrapperWorld(t, sleeper("w1", map[string]any{configuration.KeyWrpStopTO: 3000}))
	w.readyWhenStarted("w1")
	resp, _ := w.answer(w.send(execCapWrapperStart, map[string]any{"name": "w1"}), 5*time.Second)
	wantOK(t, resp)
	id := w.send(execCapWrapperRestart, map[string]any{"name": "w1"})
	time.Sleep(100 * time.Millisecond)
	w.stoppd = true
	w.loop.Stop()
	w.noAnswer(id, 300*time.Millisecond)
}

// An unknown capacity of the execution family is answered, not left to the
// caller's deadline (engine/README.md EC-5).
//
//brique:covers EC-5
func TestAnUnknownExecutionCapacityIsAnsweredNotFound(t *testing.T) {
	w := newWrapperWorld(t, sleeper("w1", nil))
	for _, capacity := range []string{"wrapper.explode", "wrapper_unknown"} {
		resp, _ := w.answer(w.send(capacity, map[string]any{"name": "w1"}), 2*time.Second)
		wantError(t, resp, circulation.ValueCodeNotFound, circulation.ValueReasonUnknownCap, false)
		if resp.Error.Details["cap"] != capacity {
			t.Fatalf("details.cap: %#v", resp.Error.Details)
		}
	}
	if w.pid("w1") != 0 {
		t.Fatal("an unknown capacity started the wrapper")
	}
}
