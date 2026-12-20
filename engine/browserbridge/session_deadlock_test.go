/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package browserbridge

import (
	"encoding/base64"
	"testing"
	"time"
)

// waitingSink answers a message only once the events the engine sent meanwhile were delivered, as the native host
// does when its IPC reader must hand those events on before it can read the answer.
type waitingSink struct {
	recordingSink
	session   *Session
	delivered chan struct{}
}

func (sink *waitingSink) Message(binding Binding, payload []byte) error {
	go func() {
		for range 40 {
			if _, err := sink.session.Deliver(binding.ChannelID, []byte("event")); err != nil {
				return
			}
		}
		close(sink.delivered)
	}()
	select {
	case <-sink.delivered:
		return nil
	case <-time.After(3 * time.Second):
		return errTestDeadlock
	}
}

var errTestDeadlock = &testError{"the events could not be delivered while the request waited"}

type testError struct{ text string }

func (e *testError) Error() string { return e.text }

// A request of the page that waits for the engine never blocks the events the engine sends meanwhile: the session
// is not locked while the sink is called (review G-01).
func TestEventsAreDeliveredWhileARequestWaitsForTheEngine(t *testing.T) {
	sink := &waitingSink{delivered: make(chan struct{})}
	session := testSession(t, sink)
	sink.session = session
	if !session.Handle(request("hello", 1, nil)).OK {
		t.Fatal("hello refused")
	}
	if opened := session.Handle(request("open", 2, map[string]any{"session_id": testSessionID, "origin": "http://127.0.0.1:8080",
		"document_id": "doc-1", "frame_id": 0, "ui_name": "root"})); !opened.OK {
		t.Fatalf("open refused: %#v", opened)
	}
	response := session.Handle(request("message", 3, map[string]any{"session_id": testSessionID, "channel_id": testChannelID,
		"payload_b64": base64.RawURLEncoding.EncodeToString([]byte("hi"))}))
	if !response.OK {
		t.Fatalf("the message failed: %#v", response)
	}
}
