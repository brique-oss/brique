/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// A user action on an instance that another operation holds is answered at once (423), never queued to run minutes
// after the page gave up on it (review X2-08).
func TestAnActionOnABusyInstanceIsAnsweredAtOnce(t *testing.T) {
	ui := &WebUI{}
	lock := ui.engineLock("demo")
	lock.Lock()
	defer lock.Unlock()
	request := httptest.NewRequest(http.MethodPost, "/api/instances/demo/stop", nil)
	request.SetPathValue("alias", "demo")
	request.SetPathValue("action", "stop")
	started := time.Now()
	_, status, err := ui.control(request)
	if status != http.StatusLocked || err != errOperationInProgress {
		t.Fatalf("status %d, err %v; want 423 and the in-progress error", status, err)
	}
	if time.Since(started) > time.Second {
		t.Fatal("the action waited for the lock")
	}
}

// An API answer that comes after the server's write timeout still reaches the page (review F-05): the handler's
// write deadline is extended past the longest handler budget.
func TestASlowAPIAnswerStillReachesThePage(t *testing.T) {
	ui := &WebUI{token: "t"}
	server := httptest.NewUnstartedServer(ui.api(func(*http.Request) (any, int, error) {
		time.Sleep(1500 * time.Millisecond)
		return map[string]string{"done": "yes"}, 0, nil
	}))
	server.Config.WriteTimeout = time.Second
	server.Start()
	defer server.Close()
	request, _ := http.NewRequest(http.MethodGet, server.URL, nil)
	request.Header.Set("Authorization", "Bearer t")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatalf("the slow answer was lost: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK || string(body) != "{\"done\":\"yes\"}\n" {
		t.Fatalf("status %d, body %q", response.StatusCode, body)
	}
}

// A refused API call carries a code the page decides on (review X3-11): an action refused because another
// operation runs is in_progress, whatever its status or its words; other errors get the code of their status.
func TestAnAPIErrorCarriesItsCode(t *testing.T) {
	ui := &WebUI{token: "t"}
	for _, c := range []struct {
		status int
		err    error
		want   string
	}{
		{http.StatusConflict, inProgress("a deployment is already running"), "in_progress"},
		{http.StatusLocked, errOperationInProgress, "in_progress"},
		{http.StatusConflict, errors.New("the instance root changed"), "conflict"},
		{http.StatusBadRequest, errors.New("enter a commit message"), "invalid"},
		{0, errors.New("ssh: connection lost"), "failed"},
	} {
		handler := ui.api(func(*http.Request) (any, int, error) { return nil, c.status, c.err })
		request := httptest.NewRequest(http.MethodGet, "/api/x", nil)
		request.Header.Set("Authorization", "Bearer t")
		recorder := httptest.NewRecorder()
		handler(recorder, request)
		var body map[string]string
		if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if body["code"] != c.want || body["error"] != c.err.Error() {
			t.Errorf("%v (%d): answered %v, want code %q", c.err, c.status, body, c.want)
		}
	}
}

// The engine's refusals keep their meaning in the API answer: a busy engine is busy, an engine code is kept,
// a local control refusal says its error_code.
func TestAnEngineRefusalKeepsItsCode(t *testing.T) {
	busy := engineIntentionRefusal("mcp.status", map[string]any{"code": "unavailable", "message": "loop is busy",
		"details": map[string]any{"reason": "busy", "outcome": "not_run"}})
	if got := webUIErrorCode(busy, 0); got != "busy" {
		t.Errorf("a busy engine gave %q", got)
	}
	missing := engineIntentionRefusal("mcp.status", map[string]any{"code": "not_found", "message": "unknown wrapper"})
	if got := webUIErrorCode(missing, 0); got != "not_found" || missing.Error() != "mcp.status refused by the engine: unknown wrapper" {
		t.Errorf("an engine refusal gave %q / %q", got, missing.Error())
	}
	stale := engineControlRefusal("the diagnosis", "stale_generation")
	if got := webUIErrorCode(stale, 0); got != "conflict" || stale.Error() != "the engine refused the diagnosis (stale_generation)" {
		t.Errorf("a control refusal gave %q / %q", got, stale.Error())
	}
}
