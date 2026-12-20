// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package wrapper

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// frames records every response the wrapper sends to the engine.
type frames struct {
	mu        sync.Mutex
	responses []ResponseMsg
}

func (f *frames) handler(conn *websocket.Conn) {
	for {
		var raw string
		if err := websocket.Message.Receive(conn, &raw); err != nil {
			return
		}
		var env struct {
			Response *ResponseMsg `json:"response"`
		}
		if json.Unmarshal([]byte(raw), &env) == nil && env.Response != nil {
			f.mu.Lock()
			f.responses = append(f.responses, *env.Response)
			f.mu.Unlock()
		}
	}
}

func (f *frames) snapshot() []ResponseMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ResponseMsg(nil), f.responses...)
}

func routerServing(t *testing.T, seen *frames, bindings ...CapacityBinding) *Router {
	t.Helper()
	server := httptest.NewServer(websocket.Handler(seen.handler))
	t.Cleanup(server.Close)
	transport := NewTransportClient("ws" + strings.TrimPrefix(server.URL, "http"))
	if err := transport.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(transport.Close)
	runtime := &Runtime{wrapperName: "w", transport: transport, registry: NewRegistry()}
	if err := runtime.registry.Load(BindingsFragment{Capacities: bindings}); err != nil {
		t.Fatal(err)
	}
	runtime.executor = NewCapacityExecutor(runtime)
	runtime.router = NewRouter(runtime)
	return runtime.router
}

func withDurations(t *testing.T, value string) {
	t.Helper()
	t.Setenv("BRIQUE_CAPACITY_MAX_DURATION_MS", value)
	durationsOnce = sync.Once{}
	t.Cleanup(func() { durationsOnce = sync.Once{} })
}

// A capacity bounds its own run (Wrapper.md §9.1): past its maximum duration the caller is answered `timeout` at once, its heartbeat
// stops, its context ends, and the result it returns later is dropped. A capacity within its bound answers as ever.
func TestACapacityPastItsMaximumDurationIsAnsweredTimeoutOnce(t *testing.T) {
	withDurations(t, `{"sub/slow.cap": 150, "quick.cap": 5000, "bad": "x"}`)
	ended := make(chan error, 1)
	release := make(chan struct{})
	seen := &frames{}
	router := routerServing(t, seen,
		CapacityBinding{Context: "sub", Name: "slow.cap", Handler: func(p *Params) (any, error) {
			stop := keepaliveEvery(p, 20*time.Millisecond)
			defer stop()
			<-p.Context().Done()
			ended <- p.Context().Err()
			<-release
			return map[string]any{"late": true}, nil
		}},
		CapacityBinding{Name: "quick.cap", Handler: func(*Params) (any, error) { return map[string]any{"ok": true}, nil }},
	)

	done := make(chan struct{})
	go func() {
		router.handleIntention(&IntentionMsg{IntentionID: "slow", To: Address{Context: "@wrapper_w:/sub", Cap: "slow.cap", Type: TypeUser}}, "")
		close(done)
	}()
	select {
	case err := <-ended:
		if err != context.DeadlineExceeded {
			t.Fatalf("the context of the call ended with %v, want its deadline", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("the context of the call did not end at its maximum duration: %+v", seen.snapshot())
	}
	deadline := time.Now().Add(2 * time.Second)
	for !hasFinal(seen.snapshot(), "slow") && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	afterTimeout := len(seen.snapshot())
	time.Sleep(100 * time.Millisecond) // the heartbeat of the handler is still running: nothing may follow the final answer
	close(release)
	<-done
	time.Sleep(50 * time.Millisecond)

	responses := seen.snapshot()
	if len(responses) != afterTimeout {
		t.Fatalf("%d message(s) left after the timeout answer: %+v", len(responses)-afterTimeout, responses[afterTimeout:])
	}
	finals := 0
	for _, response := range responses {
		if response.Status == StatusRunning {
			continue
		}
		finals++
		if response.Status != StatusError || response.Error == nil || response.Error.Code != "timeout" || response.Error.Details["reason"] != "max_duration_exceeded" {
			t.Fatalf("final answer %+v, want the error timeout (max_duration_exceeded)", response)
		}
	}
	if finals != 1 {
		t.Fatalf("%d final answers, want exactly one", finals)
	}

	router.handleIntention(&IntentionMsg{IntentionID: "quick", To: Address{Context: "@wrapper_w:/", Cap: "quick.cap", Type: TypeUser}}, "")
	time.Sleep(50 * time.Millisecond)
	last := seen.snapshot()[len(seen.snapshot())-1]
	if last.IntentionID != "quick" || last.Status != StatusOK {
		t.Fatalf("a capacity within its bound answered %+v", last)
	}
}

func TestTheMaximumDurationOfACapacityComesFromTheEngineOrTheDefault(t *testing.T) {
	withDurations(t, `{"finance/invoice.check": 1800000, "solve": 0, "x": -5}`)
	t.Setenv("BRIQUE_MAX_DURATION_MS", "")
	if got := maxDuration("/finance/", "invoice.check"); got != 30*time.Minute {
		t.Fatalf("declared bound: %s", got)
	}
	for _, name := range []string{"solve", "x", "other"} {
		if got := maxDuration("", name); got != 2*time.Minute {
			t.Fatalf("%s: %s, want the default 2 min", name, got)
		}
	}
}

func TestAnAwaitedCallIsGivenUpAfterTheSilenceSetting(t *testing.T) {
	t.Setenv("BRIQUE_CALL_SILENCE_MS", "")
	if callSilence() != 10*time.Second {
		t.Fatalf("default silence %s, want 10 s", callSilence())
	}
	t.Setenv("BRIQUE_CALL_SILENCE_MS", "250")
	if callSilence() != 250*time.Millisecond {
		t.Fatalf("silence %s, want 250 ms", callSilence())
	}
}

func hasFinal(responses []ResponseMsg, id string) bool {
	for _, response := range responses {
		if response.IntentionID == id && response.Status != StatusRunning {
			return true
		}
	}
	return false
}

func keepaliveEvery(p *Params, period time.Duration) func() { return keepalive(p.NotifyRunning, period) }
