// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package wrapper

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

// engineSide is the engine end of the WebSocket of a real Runtime.Run: it sends intentions and collects what the wrapper writes.
type engineSide struct {
	conns    chan *websocket.Conn
	received chan map[string]any
	conn     *websocket.Conn
}

func startRuntime(t *testing.T, fragment BindingsFragment, env map[string]string) (*engineSide, chan error) {
	t.Helper()
	side := &engineSide{conns: make(chan *websocket.Conn, 1), received: make(chan map[string]any, 64)}
	server := httptest.NewServer(websocket.Handler(func(conn *websocket.Conn) {
		side.conns <- conn
		for {
			var raw string
			if err := websocket.Message.Receive(conn, &raw); err != nil {
				return
			}
			var message map[string]any
			if json.Unmarshal([]byte(raw), &message) == nil {
				side.received <- message
			}
		}
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	contextJSON := `{"brique":{"engine_config":{"communication":{"interfaces":[{"name":"w","type":"wrapper","driver":"ws","config":{"path":"/ws"}}]}}}}`
	if err := os.WriteFile(filepath.Join(dir, "context.json"), []byte(contextJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BRIQUE_CTX_DIR", dir)
	t.Setenv("BRIQUE_CTX_ID", "/root/test")
	t.Setenv("BRIQUE_WRAPPER_NAME", "w")
	t.Setenv("BRIQUE_WS_URL", "ws"+strings.TrimPrefix(server.URL, "http"))
	for name, value := range env {
		t.Setenv(name, value)
	}
	runtime := NewRuntime()
	done := make(chan error, 1)
	go func() { done <- runtime.Run(func(*Runtime) BindingsFragment { return fragment }) }()
	select {
	case side.conn = <-side.conns:
	case <-time.After(5 * time.Second):
		t.Fatal("the wrapper did not connect")
	}
	ready := side.next(t)
	if intention, _ := ready["intention"].(map[string]any); intention == nil || intention["to"].(map[string]any)["cap"] != CapWrapperReady {
		t.Fatalf("the first message is not wrapper_ready: %v", ready)
	}
	return side, done
}

func (e *engineSide) next(t *testing.T) map[string]any {
	t.Helper()
	select {
	case message := <-e.received:
		return message
	case <-time.After(5 * time.Second):
		t.Fatal("no message from the wrapper")
		return nil
	}
}

func (e *engineSide) call(t *testing.T, id, capacity string, from Address) {
	t.Helper()
	envelope := Envelope{Kind: KindIntention, Ts: utcNow(), Intention: &IntentionMsg{
		IntentionID: id, AwaitResponse: true, From: from,
		To: Address{Context: "@wrapper_w:/", Cap: capacity, Type: TypeUser},
	}}
	raw, _ := json.Marshal(envelope)
	if err := websocket.Message.Send(e.conn, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func (e *engineSide) stop(t *testing.T) {
	t.Helper()
	raw, _ := json.Marshal(Envelope{Kind: KindIntention, Ts: utcNow(), Intention: &IntentionMsg{
		IntentionID: "stop", To: Address{Context: "@wrapper_w:/", Cap: CapWrapperStop, Type: TypeExecution},
	}})
	if err := websocket.Message.Send(e.conn, string(raw)); err != nil {
		t.Fatal(err)
	}
}

// response waits for the final response to id, skipping running acknowledgements.
func (e *engineSide) response(t *testing.T, id string) map[string]any {
	t.Helper()
	for {
		message := e.next(t)
		response, _ := message["response"].(map[string]any)
		if response != nil && response["intention_id"] == id && response["status"] != StatusRunning {
			return response
		}
	}
}

func waitDone(t *testing.T, done chan error, within time.Duration) {
	t.Helper()
	select {
	case <-done:
	case <-time.After(within):
		t.Fatalf("Run did not return within %v", within)
	}
}

func TestAPanickingHandlerAnswersAnInternalFailure(t *testing.T) {
	side, done := startRuntime(t, BindingsFragment{Capacities: []CapacityBinding{
		{Name: "boom", Handler: func(*Params) (any, error) { panic("secret detail that must not leak") }},
	}}, nil)
	side.call(t, "i1", "boom", Address{})
	response := side.response(t, "i1")
	failure, _ := response["error"].(map[string]any)
	if response["status"] != StatusError || failure == nil || failure["code"] != "internal" {
		t.Fatalf("expected an internal failure, got %v", response)
	}
	if details, _ := failure["details"].(map[string]any); details == nil || details["error_id"] == nil {
		t.Fatalf("the failure carries no error id: %v", failure)
	}
	if strings.Contains(failure["message"].(string), "secret detail") {
		t.Fatalf("the panic value leaked into the response: %v", failure)
	}
	side.stop(t)
	waitDone(t, done, 5*time.Second)
}

// order records the phases of a stop as they happen.
type order struct {
	mu     sync.Mutex
	phases []string
}

func (o *order) add(phase string) { o.mu.Lock(); o.phases = append(o.phases, phase); o.mu.Unlock() }
func (o *order) get() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.phases...)
}

func waitingFragment(o *order, started chan struct{}) BindingsFragment {
	return BindingsFragment{
		Capacities: []CapacityBinding{{Name: "wait", Handler: func(p *Params) (any, error) {
			close(started)
			<-p.Context().Done()
			o.add("handler-ended")
			return nil, p.Context().Err()
		}}},
		Cancel:   []func(){func() { o.add("cancel") }},
		Shutdown: []func(){func() { o.add("shutdown") }},
	}
}

func TestAStopCancelsTheWorkBeforeWaitingForTheHandlers(t *testing.T) {
	o := &order{}
	started := make(chan struct{})
	side, done := startRuntime(t, waitingFragment(o, started), nil)
	side.call(t, "i1", "wait", Address{})
	<-started
	side.stop(t)
	waitDone(t, done, 5*time.Second)
	if got := strings.Join(o.get(), ","); got != "cancel,handler-ended,shutdown" {
		t.Fatalf("stop phases = %s, want cancel,handler-ended,shutdown", got)
	}
}

func TestALostConnectionCancelsTheWork(t *testing.T) {
	o := &order{}
	started := make(chan struct{})
	side, done := startRuntime(t, waitingFragment(o, started), nil)
	side.call(t, "i1", "wait", Address{})
	<-started
	_ = side.conn.Close()
	waitDone(t, done, 5*time.Second)
	if got := strings.Join(o.get(), ","); got != "cancel,handler-ended,shutdown" {
		t.Fatalf("phases after a lost connection = %s", got)
	}
}

func TestYieldLetsAnotherCallRunOnAOneSlotWrapper(t *testing.T) {
	release := make(chan struct{})
	firstStarted := make(chan struct{})
	side, done := startRuntime(t, BindingsFragment{Capacities: []CapacityBinding{
		{Name: "first", Handler: func(p *Params) (any, error) {
			close(firstStarted)
			resume := p.Yield()
			<-release
			resume()
			return map[string]any{"who": "first"}, nil
		}},
		{Name: "second", Handler: func(*Params) (any, error) {
			close(release)
			return map[string]any{"who": "second"}, nil
		}},
	}}, map[string]string{"BRIQUE_MAX_CONCURRENCY": "1"})
	side.call(t, "a", "first", Address{})
	<-firstStarted
	side.call(t, "b", "second", Address{})
	for _, id := range []string{"b", "a"} {
		if response := side.response(t, id); response["status"] != StatusOK {
			t.Fatalf("%s: %v", id, response)
		}
	}
	side.stop(t)
	waitDone(t, done, 5*time.Second)
}

func TestCallerIsTheOriginAddressOfTheIntention(t *testing.T) {
	side, done := startRuntime(t, BindingsFragment{Capacities: []CapacityBinding{
		{Name: "who", Handler: func(p *Params) (any, error) {
			caller := p.Caller()
			return map[string]any{"context": caller.Context, "cap": caller.Cap, "type": caller.Type}, nil
		}},
	}}, nil)
	side.call(t, "i1", "who", Address{Context: "/root/agentic", Cap: "pilot.activate", Type: TypeExecution})
	payload, _ := side.response(t, "i1")["payload"].(map[string]any)
	if payload["context"] != "/root/agentic" || payload["cap"] != "pilot.activate" || payload["type"] != TypeExecution {
		t.Fatalf("caller = %v", payload)
	}
	side.stop(t)
	waitDone(t, done, 5*time.Second)
}

func TestOutsideACallTheNewAccessorsAreHarmless(t *testing.T) {
	var p *Params
	if p.Context() == nil || p.Caller() != (Address{}) {
		t.Fatal("nil params must give a background context and a zero caller")
	}
	p.Yield()()
	if err := NewRegistry().Load(BindingsFragment{Cancel: []func(){nil}}); err == nil {
		t.Fatal("a nil cancel hook was accepted")
	}
}

// sendUnawaited sends an intention that does not ask for an answer.
func (e *engineSide) sendUnawaited(t *testing.T, id, capacity, kind string, params map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(Envelope{Kind: KindIntention, Ts: utcNow(), Intention: &IntentionMsg{
		IntentionID: id, AwaitResponse: false, Params: params,
		To: Address{Context: "@wrapper_w:/", Cap: capacity, Type: kind},
	}})
	if err := websocket.Message.Send(e.conn, string(raw)); err != nil {
		t.Fatal(err)
	}
}

// Every wrapper runtime answers every capacity and Matter call, even one that does not ask for an answer: the engine correlates
// the answer of a call it delivered. A refusal of a full queue is answered too.
func TestEveryCallIsAnsweredEvenUnawaited(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	side, done := startRuntime(t, BindingsFragment{
		Capacities: []CapacityBinding{
			{Name: "ok", Handler: func(*Params) (any, error) { return map[string]any{"done": true}, nil }},
			{Name: "fail", Handler: func(*Params) (any, error) { return nil, newPublicError("invalid", "refused on purpose", "on_purpose") }},
			{Name: "hold", Handler: func(*Params) (any, error) { started <- struct{}{}; <-release; return nil, nil }},
		},
		Matters: []MatterBinding{{Name: "m", Read: func() (any, error) { return "v", nil }}},
	}, map[string]string{"BRIQUE_MAX_CONCURRENCY": "1", "BRIQUE_QUEUE_LIMIT": "1"})

	side.sendUnawaited(t, "u1", "ok", TypeUser, nil)
	if response := side.response(t, "u1"); response["status"] != StatusOK {
		t.Fatalf("unawaited success: %v", response)
	}
	side.sendUnawaited(t, "u2", "fail", TypeUser, nil)
	if response := side.response(t, "u2"); response["status"] != StatusError {
		t.Fatalf("unawaited failure: %v", response)
	}
	side.sendUnawaited(t, "u3", CapMatterRead, TypeMatter, map[string]any{"matter_id": "m"})
	if response := side.response(t, "u3"); response["status"] != StatusOK {
		t.Fatalf("unawaited matter read: %v", response)
	}

	side.sendUnawaited(t, "h1", "hold", TypeUser, nil) // takes the one slot
	<-started
	side.sendUnawaited(t, "h2", "hold", TypeUser, nil) // waits in the queue of one
	side.sendUnawaited(t, "h3", "hold", TypeUser, nil) // refused
	response := side.response(t, "h3")
	if failure, _ := response["error"].(map[string]any); failure == nil || failure["details"].(map[string]any)["reason"] != "busy" {
		t.Fatalf("an unawaited call refused by a full queue is answered busy: %v", response)
	}
	close(release)
	side.response(t, "h1")
	side.response(t, "h2")
	side.stop(t)
	waitDone(t, done, 5*time.Second)
}

// A call releases what it posted when its callee answers an error, and the unconsumed references of its result when the
// capacity that made it ends (Wrapper.md §17.3), as in every wrapper runtime.
func TestACallReleasesWhatItPostedOnAnErrorAndItsUnreadResults(t *testing.T) {
	reports := make(chan string, 4)
	side, done := startRuntime(t, BindingsFragment{Capacities: []CapacityBinding{{Name: "caller", Handler: func(p *Params) (any, error) {
		result, err := p.Call(Address{Context: "/root/other", Cap: "other.cap", Type: TypeUser}, map[string]any{"text": strings.Repeat("x", transitInlineLimit+1)})
		if err != nil {
			reports <- "error"
			return nil, nil
		}
		value, _ := result.Value("echo")
		reports <- value.(string)
		return nil, nil
	}}}}, nil)
	child := func() map[string]any {
		for {
			message := side.next(t)
			if intention, _ := message["intention"].(map[string]any); intention != nil {
				return intention
			}
		}
	}
	answer := func(intention map[string]any, status string, payload map[string]any, failure map[string]any) {
		raw, _ := json.Marshal(map[string]any{"kind": KindResponse, "response": map[string]any{
			"intention_id": intention["intention_id"], "status": status, "payload": payload, "error": failure}})
		if err := websocket.Message.Send(side.conn, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	postedFile := func(intention map[string]any) string {
		return intention["params"].(map[string]any)["text"].(map[string]any)["@file"].(string)
	}

	side.call(t, "c1", "caller", Address{})
	first := child()
	file := postedFile(first)
	answer(first, StatusError, nil, map[string]any{"code": "not_found", "message": "no such capacity"})
	if report := <-reports; report != "error" {
		t.Fatalf("report %q", report)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("the file posted for a callee that answered an error remains: %v", err)
	}
	side.response(t, "c1")

	side.call(t, "c2", "caller", Address{})
	second := child()
	_ = os.Remove(postedFile(second))
	returned := filepath.Join(filepath.Dir(postedFile(second)), "transit_"+newID()+".bin")
	if err := os.WriteFile(returned, []byte(`"unread"`), 0o600); err != nil {
		t.Fatal(err)
	}
	answer(second, StatusOK, map[string]any{"echo": "done", "file": map[string]any{"@file": returned, "format": "json"}}, nil)
	if report := <-reports; report != "done" {
		t.Fatalf("report %q", report)
	}
	side.response(t, "c2")
	if _, err := os.Stat(returned); !os.IsNotExist(err) {
		t.Fatalf("an unread reference of a call result remains after the capacity ended: %v", err)
	}
	side.stop(t)
	waitDone(t, done, 5*time.Second)
}

func TestPostedByListsOnlyWhatTheEmissionProduced(t *testing.T) {
	file := map[string]any{"@file": "/x", "format": "json"}
	if got := postedBy(file, file); len(got) != 0 {
		t.Fatalf("a reference the caller gave is not released by the call: %v", got)
	}
	if got := postedBy("big", file); len(got) != 1 {
		t.Fatalf("an emitted reference: %v", got)
	}
	if got := postedBy([]any{"a", "big", file}, []any{"a", file, file}); len(got) != 1 {
		t.Fatalf("only the elements the emission turned into references: %v", got)
	}
}

// Failures are answered as in every runtime: an unknown capacity is not_found/unknown_cap, a typed error travels up unchanged, any
// other failure is internal/wrapper_capacity_failed with an error_id.
func TestFailuresAreAnsweredAsInEveryRuntime(t *testing.T) {
	side, done := startRuntime(t, BindingsFragment{Capacities: []CapacityBinding{
		{Name: "typed", Handler: func(*Params) (any, error) {
			return nil, &CallError{Code: "refused", Message: "typed on purpose", Details: map[string]any{"reason": "busy", "n": 3}}
		}},
		{Name: "fail", Handler: func(*Params) (any, error) { return nil, errors.New("a secret detail") }},
	}}, nil)
	check := func(id, capacity, code, reason string) map[string]any {
		side.call(t, id, capacity, Address{})
		failure, _ := side.response(t, id)["error"].(map[string]any)
		details, _ := failure["details"].(map[string]any)
		if failure["code"] != code || details["reason"] != reason {
			t.Fatalf("%s: %v", capacity, failure)
		}
		return failure
	}
	check("f1", "unknown", "not_found", "unknown_cap")
	if typed := check("f2", "typed", "refused", "busy"); typed["message"] != "typed on purpose" || typed["details"].(map[string]any)["n"] != float64(3) {
		t.Fatalf("a typed error does not travel up unchanged: %v", typed)
	}
	if generic := check("f3", "fail", "internal", "wrapper_capacity_failed"); generic["message"] != "wrapper capacity failed" || generic["details"].(map[string]any)["error_id"] == nil {
		t.Fatalf("generic failure: %v", generic)
	}
	side.stop(t)
	waitDone(t, done, 5*time.Second)
}

// A handler waiting for the response of an outbound call must not hold the process once the connection is lost: the
// pending calls are cancelled before the handlers are waited for (as in Python and Rust).
func TestALostConnectionFreesAHandlerWaitingForACall(t *testing.T) {
	started := make(chan struct{})
	failed := make(chan error, 1)
	side, done := startRuntime(t, BindingsFragment{Capacities: []CapacityBinding{{Name: "ask", Handler: func(p *Params) (any, error) {
		close(started)
		_, err := p.Outbound().EmitAndWait(OutboundParams{ToContext: "/root/other", ToCap: "never", ToType: TypeUser, AwaitResponse: true})
		failed <- err
		return nil, err
	}}}}, map[string]string{"BRIQUE_CALL_SILENCE_MS": "20000"})
	side.call(t, "i1", "ask", Address{})
	<-started
	time.Sleep(100 * time.Millisecond) // the call is sent and waits
	_ = side.conn.Close()
	waitDone(t, done, 5*time.Second)
	var refused *CallError
	if err := <-failed; !errors.As(err, &refused) || refused.Code != "cancelled" {
		t.Fatalf("the waiting call ended with %v, want a cancelled CallError", err)
	}
	correlator := NewAwaitCorrelator()
	correlator.CancelAll("stopped")
	if _, err := correlator.Register("late"); !errors.As(err, &refused) || refused.Code != "cancelled" {
		t.Fatalf("a wait registered after CancelAll = %v, want a cancelled CallError", err)
	}
}
