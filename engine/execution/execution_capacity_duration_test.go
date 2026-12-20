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
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"brique_engine/engine/circulation"
)

// A DSL capacity that works is an active capacity (wrapper/Wrapper.md §9.1): it sends its caller a `running` while it
// works, it is answered `timeout` (max_duration_exceeded) once its brique.max_duration_s is reached, and the result its
// steps lead to afterwards is dropped.
func TestADSLCapacitySaysRunningAndStopsAtItsMaximumDuration(t *testing.T) {
	previous := heartbeatPeriod
	heartbeatPeriod = 50 * time.Millisecond
	t.Cleanup(func() { heartbeatPeriod = previous })

	l, commCh, _ := newExecutionLoopHarness(nil)
	dir := t.TempDir()
	l.capRoot = dir
	writeDSLTestCap(t, dir, "cap.orch.long", map[string]any{
		"brique": map[string]any{"cap_name": "cap.orch.long", "kind": "dsl", "max_duration_s": 1},
		"functional": map[string]any{"#root": map[string]any{
			"role": "test orchestration", "inputs": map[string]any{}, "outputs": map[string]any{}, "effects": map[string]any{},
			"transformation_contract": map[string]any{"from": []any{}, "to": []any{}, "affecting": []any{}, "morphing": "Input becomes orchestrated result."},
			"resolution":              map[string]any{"invoke": map[string]any{"@capacity": "/ctx/root/long.step"}},
		}},
	})

	release := make(chan struct{})
	var mu sync.Mutex
	var toCaller []circulation.Response
	go func() {
		for msg := range commCh {
			switch {
			case msg.Kind == circulation.ValueKindIntention && msg.Intention.To.Cap == "long.step":
				step := msg.Intention
				go func() { // the step says running until released, then answers
					answer := func(status string) {
						l.dispatchResponse(circulation.Message{Kind: circulation.ValueKindResponse, Response: circulation.Response{
							IntentionID: step.IntentionID, Status: status, To: step.From, From: step.To, Payload: map[string]any{},
						}})
					}
					for {
						select {
						case <-release:
							answer(circulation.ValueStatusOK)
							return
						case <-time.After(50 * time.Millisecond):
							answer(circulation.ValueStatusRunning)
						}
					}
				}()
			case msg.Kind == circulation.ValueKindResponse && msg.Response.IntentionID == "orch-long":
				mu.Lock()
				toCaller = append(toCaller, msg.Response)
				mu.Unlock()
			}
		}
	}()

	in := circulation.Intention{
		IntentionID: "orch-long", AwaitResponse: true,
		To:   circulation.Address{Context: "/ctx/root", Cap: "cap.orch.long", Type: circulation.ValueTypeUser},
		From: circulation.Address{Context: "/ctx/caller", Cap: "caller", Type: circulation.ValueTypeUser},
	}
	finished := make(chan struct{})
	go func() {
		l.runDSLOrchestrator(circulation.Message{Kind: circulation.ValueKindIntention, Intention: in})
		close(finished)
	}()

	finals := func() []circulation.Response {
		mu.Lock()
		defer mu.Unlock()
		var out []circulation.Response
		for _, response := range toCaller {
			if response.Status != circulation.ValueStatusRunning {
				out = append(out, response)
			}
		}
		return out
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(finals()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	got := finals()
	if len(got) != 1 || got[0].Status != circulation.ValueStatusError || got[0].Error == nil ||
		got[0].Error.Code != circulation.ValueCodeTimeout || got[0].Error.Details[circulation.KeyReason] != circulation.ValueReasonMaxDurationExceeded {
		t.Fatalf("answer at the maximum duration: %+v, want one timeout (max_duration_exceeded)", got)
	}
	mu.Lock()
	running := len(toCaller) - 1
	afterTimeout := len(toCaller)
	mu.Unlock()
	if running < 5 {
		t.Fatalf("the caller heard %d running in about 1 s, want one every heartbeat", running)
	}
	time.Sleep(150 * time.Millisecond) // nothing may follow the final answer
	close(release)
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("the capacity did not end once its step answered")
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(toCaller) != afterTimeout {
		t.Fatalf("%d message(s) reached the caller after the timeout answer: %+v", len(toCaller)-afterTimeout, toCaller[afterTimeout:])
	}
}

func TestTheCapacityDurationsOfAWrapperAreReadFromItsDescriptors(t *testing.T) {
	boundary := t.TempDir()
	write := func(rel, name string, brique map[string]any) {
		dir := filepath.Join(boundary, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Join(dir, "capacity"), 0o755); err != nil {
			t.Fatal(err)
		}
		if rel != "" {
			if err := os.WriteFile(filepath.Join(dir, "context.json"), []byte("{}"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		raw, _ := json.Marshal(map[string]any{"brique": brique})
		if err := os.WriteFile(filepath.Join(dir, "capacity", name+".json"), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("", "solve", map[string]any{"cap_name": "solve", "wrapper": "w", "max_duration_s": 600})
	write("", "quick", map[string]any{"cap_name": "quick", "wrapper": "w"})
	write("", "other.wrapper", map[string]any{"cap_name": "other.wrapper", "wrapper": "v", "max_duration_s": 60})
	write("", "too.long", map[string]any{"cap_name": "too.long", "wrapper": "w", "max_duration_s": 172801})
	write("", "fraction", map[string]any{"cap_name": "fraction", "wrapper": "w", "max_duration_s": 1.5})
	write("finance/reglement", "pay", map[string]any{"cap_name": "pay", "wrapper": "w", "max_duration_s": 1800})
	// a directory that is not a Context is never read
	if err := os.MkdirAll(filepath.Join(boundary, "code", "capacity"), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"brique": map[string]any{"cap_name": "hidden", "wrapper": "w", "max_duration_s": 5}})
	_ = os.WriteFile(filepath.Join(boundary, "code", "capacity", "hidden.json"), raw, 0o644)
	if err := os.WriteFile(filepath.Join(boundary, "finance", "context.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := wrapperCapacityDurations(boundary, "w")
	want := map[string]int64{"solve": 600000, "finance/reglement/pay": 1800000}
	if len(got) != len(want) || got["solve"] != want["solve"] || got["finance/reglement/pay"] != want["finance/reglement/pay"] {
		t.Fatalf("durations %v, want %v", got, want)
	}
	if env := capacityDurationsEnv(boundary, "nobody"); env != "" {
		t.Fatalf("a wrapper without a declared bound gets %q", env)
	}
}

// Work that lasts (a wrapper being built or started before it takes a call) tells its caller so every heartbeatPeriod,
// and stops at once when it ends; a caller that does not wait for an answer hears nothing.
func TestTheEngineSaysRunningWhileAWrapperIsMadeReady(t *testing.T) {
	previous := heartbeatPeriod
	heartbeatPeriod = 20 * time.Millisecond
	t.Cleanup(func() { heartbeatPeriod = previous })
	l, commCh, _ := newExecutionLoopHarness(nil)
	in := circulation.Intention{
		IntentionID: "waits", AwaitResponse: true,
		To:   circulation.Address{Context: "/ctx/root", Cap: "slow.cap", Type: circulation.ValueTypeUser},
		From: circulation.Address{Context: "/ctx/caller", Cap: "caller", Type: circulation.ValueTypeUser},
	}
	stop := l.runningHeartbeat(in, nil)
	time.Sleep(110 * time.Millisecond)
	stop()
	stop() // stopping twice is harmless
	count := 0
	for drained := false; !drained; {
		select {
		case msg := <-commCh:
			if msg.Kind != circulation.ValueKindResponse || msg.Response.Status != circulation.ValueStatusRunning ||
				msg.Response.IntentionID != "waits" || msg.Response.To != in.From || msg.Response.From != in.To {
				t.Fatalf("unexpected message %+v", msg)
			}
			count++
		default:
			drained = true
		}
	}
	if count < 3 {
		t.Fatalf("%d running in 110 ms, want one every 20 ms", count)
	}
	time.Sleep(60 * time.Millisecond)
	if len(commCh) != 0 {
		t.Fatal("the heartbeat went on after stop")
	}
	in.AwaitResponse = false
	l.runningHeartbeat(in, nil)()
	time.Sleep(60 * time.Millisecond)
	if len(commCh) != 0 {
		t.Fatal("a caller that does not wait heard a running")
	}
}
