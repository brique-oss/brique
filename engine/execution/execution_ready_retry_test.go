/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
)

// readyFailureReason returns the reason of the response to id, draining what else the loop sent.
func readyFailureReason(t *testing.T, commCh, traceCh chan circulation.Message, id string) string {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-traceCh:
		case out := <-commCh:
			if out.Kind != circulation.ValueKindResponse || out.Response.IntentionID != id {
				continue
			}
			if out.Response.Error == nil {
				return ""
			}
			reason, _ := out.Response.Error.Details[circulation.KeyReason].(string)
			return reason
		case <-deadline:
			t.Fatalf("no response to %s", id)
		}
	}
}

// A readiness failure ends with the launch that caused it (zone C-02): the calls of that moment fail at once, a later
// call starts the wrapper again, and wrapper.restart starts it again at once.
//
//brique:covers wrapper.restart | A recorded readiness failure is cleared before the start
//brique:covers wrapper.restart | code refused, reason wrapper_readiness_timeout, outcome not_run
//brique:covers wrapper.start | A wrapper whose readiness already failed is not started again on each call
func TestAReadinessFailureIsNotKeptBeyondItsLaunch(t *testing.T) {
	l, commCh, traceCh := newExecutionLoopHarness(map[string]any{
		configuration.KeyWrappers: []any{
			map[string]any{configuration.KeyWrpName: "w1", configuration.KeyWrpMode: configuration.ValueConfigStyleInterpreted,
				configuration.KeyWrpReadyTO: 200, configuration.KeyWrpRun: map[string]any{configuration.KeyWrpCmd: []any{"sleep", "30"}}},
		},
	})
	// The wrapper runs in its code directory: without it the launch itself fails, and the readiness is never reached.
	l.frame.ContextDir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(l.frame.ContextDir, "code", "w1"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		st := l.frame.Wrappers["w1"]
		st.Lock()
		pid := st.PID
		st.Unlock()
		l.killWrapperProc("w1", pid)
	})
	call := func(id string) string {
		go l.ensureWrapperReady("w1", circulation.Intention{IntentionID: id, Correlation: &circulation.Correlation{}})
		return readyFailureReason(t, commCh, traceCh, id)
	}
	if reason := call("first"); reason != circulation.ValueReasonWrapperTimeout {
		t.Fatalf("first call reason = %q, want a readiness timeout", reason)
	}
	if reason := call("same-launch"); reason != circulation.ValueReasonWrapperFailedReady {
		t.Fatalf("a call right after the failure = %q, want the failure at once", reason)
	}
	st := l.frame.Wrappers["w1"]
	st.Lock()
	st.ReadyFailedAt = time.Now().Add(-readinessRetryAfter)
	st.Unlock()
	if reason := call("later"); reason != circulation.ValueReasonWrapperTimeout {
		t.Fatalf("a later call = %q, want a new launch (timing out again)", reason)
	}
	go l.execWrapperRestart(circulation.Intention{IntentionID: "restart", Params: map[string]any{circulation.KeyName: "w1"}, Correlation: &circulation.Correlation{}})
	if reason := readyFailureReason(t, commCh, traceCh, "restart"); reason != circulation.ValueReasonWrapperTimeout {
		t.Fatalf("wrapper.restart right after a failure = %q, want a new launch", reason)
	}
}

//brique:covers wrapper.start | A wrapper whose readiness already failed is not started again on each call
func TestABuildFailureIsRetriedOnceTheSourceChanged(t *testing.T) {
	failed := time.Now()
	st := &junction.WrapperState{}
	st.FailReadiness(&wrapperBuildError{errors.New("compile error")}, false)
	st.ReadyFailedAt = failed
	if readinessRetryDue(st, failed.Add(-time.Minute), failed.Add(time.Hour)) {
		t.Fatal("a build failure was retried with the same source")
	}
	if !readinessRetryDue(st, failed.Add(time.Second), failed.Add(time.Second)) {
		t.Fatal("a build failure was not retried once the source changed")
	}
}

// A call that waits while another one builds or starts its wrapper, and whose wait ends first, is told the wrapper
// is still starting: a transient refusal, its intention not sent, never the failure of the wrapper (review X3-12).
//
//brique:covers wrapper.start | code unavailable, reason wrapper_starting, outcome not_run
//brique:covers wrapper.restart | code unavailable, reason wrapper_starting, outcome not_run
func TestACallWaitingForAWrapperThatStartsIsToldItIsStarting(t *testing.T) {
	l, commCh, traceCh := newExecutionLoopHarness(map[string]any{
		configuration.KeyWrappers: []any{
			map[string]any{configuration.KeyWrpName: "w1", configuration.KeyWrpMode: configuration.ValueConfigStyleInterpreted,
				configuration.KeyWrpReadyTO: 100, configuration.KeyWrpRun: map[string]any{configuration.KeyWrpCmd: []any{"sleep", "30"}}},
		},
	})
	l.frame.ContextDir = t.TempDir()
	if err := os.MkdirAll(filepath.Join(l.frame.ContextDir, "code", "w1"), 0o700); err != nil {
		t.Fatal(err)
	}
	st := l.frame.Wrappers["w1"]
	st.Lock()
	st.ProcState = junction.ProcStarting
	st.SetStarting(true)
	st.SetReadyCh()
	st.Unlock()
	go l.ensureWrapperReady("w1", circulation.Intention{IntentionID: "waiting", Correlation: &circulation.Correlation{}})
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-traceCh:
			continue
		case out := <-commCh:
			if out.Kind != circulation.ValueKindResponse || out.Response.IntentionID != "waiting" {
				continue
			}
			problem := out.Response.Error
			if problem == nil || problem.Code != circulation.ValueCodeUnavailable ||
				problem.Details[circulation.KeyReason] != circulation.ValueReasonWrapperStarting ||
				circulation.OutcomeOf(out.Response) != circulation.ValueOutcomeNotRun {
				t.Fatalf("the waiting call got %+v, want unavailable/wrapper_starting not_run", problem)
			}
			return
		case <-deadline:
			t.Fatal("the waiting call was not answered")
		}
	}
}
