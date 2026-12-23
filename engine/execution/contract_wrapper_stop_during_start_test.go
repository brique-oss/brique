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

import (
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
)

// A wrapper.stop that arrives while a wrapper starts ends that start: the call
// that started it and the calls that wait for it are all answered, refused,
// reason wrapper_stopped, outcome not_run. None of them is told the wrapper is
// ready, and none is left without an answer.
//
//brique:covers wrapper.start | code refused, reason wrapper_stopped
//brique:covers wrapper.restart | code refused, reason wrapper_stopped
func TestWrapperStartContractAStopDuringTheStartAnswersEveryWaiter(t *testing.T) {
	w := newWrapperWorld(t, sleeper("w1", map[string]any{configuration.KeyWrpStopTO: 100}))
	starter := w.send(execCapWrapperStart, map[string]any{"name": "w1"})
	for end := time.Now().Add(3 * time.Second); w.pid("w1") == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the wrapper process did not start")
		}
	}
	waiter := w.send(execCapWrapperStart, map[string]any{"name": "w1"})
	time.Sleep(50 * time.Millisecond)
	if w.proc("w1") != junction.ProcRunning {
		t.Fatalf("the wrapper is %s, not started and waiting for readiness", w.proc("w1"))
	}

	stop := w.send(execCapWrapperStopCmd, map[string]any{"name": "w1"})
	pending := map[string]bool{starter: true, waiter: true, stop: true}
	deadline := time.After(5 * time.Second)
	for len(pending) > 0 {
		select {
		case msg := <-w.comm:
			if msg.Kind != circulation.ValueKindResponse || !pending[msg.Response.IntentionID] || msg.Response.Status == circulation.ValueStatusRunning {
				continue
			}
			id := msg.Response.IntentionID
			delete(pending, id)
			if id == stop {
				wantOK(t, msg.Response)
				continue
			}
			wantError(t, msg.Response, circulation.ValueCodeRefused, circulation.ValueReasonWrapperStopped, true)
		case <-deadline:
			t.Fatalf("left without an answer: %v", pending)
		}
	}
}
