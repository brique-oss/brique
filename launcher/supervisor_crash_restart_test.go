/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func startCrashTestSupervisor(t *testing.T, delays []time.Duration) *Supervisor {
	t.Helper()
	engine := buildSupervisorTestEngine(t)
	store := Store{Directory: filepath.Join(t.TempDir(), "launcher")}
	if _, err := store.Add(context.Background(), AddOptions{Alias: "managed", RootPath: supervisorTestRoot(t), EnginePath: engine}); err != nil {
		t.Fatal(err)
	}
	runtimeDirectory, err := os.MkdirTemp("/tmp", "brique-launcher-crash-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDirectory) })
	supervisor, err := NewSupervisor(SupervisorOptions{Store: store, RuntimeDirectory: runtimeDirectory,
		StartTimeout: 15 * time.Second, StopTimeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	supervisor.crashRestartDelays = delays
	t.Cleanup(func() { _ = supervisor.Shutdown(context.Background()) })
	if status, err := supervisor.Start(context.Background(), "managed"); err != nil || status.State != StateReady {
		t.Fatalf("start = %#v, %v", status, err)
	}
	return supervisor
}

// crash kills the engine the supervisor runs, as a crash or an OOM kill would, and returns its PID.
func crash(t *testing.T, supervisor *Supervisor) int {
	t.Helper()
	supervisor.mu.Lock()
	process := supervisor.entries["managed"].command.Process
	supervisor.mu.Unlock()
	if err := process.Kill(); err != nil {
		t.Fatal(err)
	}
	return process.Pid
}

func waitStatus(t *testing.T, supervisor *Supervisor, within time.Duration, accept func(Status) bool) Status {
	t.Helper()
	var status Status
	for deadline := time.Now().Add(within); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		status, _ = supervisor.Status(context.Background(), "managed")
		if accept(status) {
			return status
		}
	}
	t.Fatalf("status not reached within %s: %#v", within, status)
	return status
}

func TestACrashedEngineIsStartedAgainWithinItsLimit(t *testing.T) {
	supervisor := startCrashTestSupervisor(t, []time.Duration{50 * time.Millisecond, 50 * time.Millisecond})
	for attempt := range 2 {
		killed := crash(t, supervisor)
		restarted := waitStatus(t, supervisor, 20*time.Second, func(status Status) bool {
			return status.State == StateReady && status.PID != 0 && status.PID != killed
		})
		if restarted.Error != "" {
			t.Fatalf("restart %d kept an error: %#v", attempt, restarted)
		}
	}
	// A third crash within the window is past the limit: the engine stays failed and says why.
	crash(t, supervisor)
	failed := waitStatus(t, supervisor, 10*time.Second, func(status Status) bool { return status.State == StateFailed })
	if !strings.Contains(failed.Error, "not restarted: 2 restarts within") {
		t.Fatalf("failed status = %#v", failed)
	}
	time.Sleep(300 * time.Millisecond)
	if status, _ := supervisor.Status(context.Background(), "managed"); status.State != StateFailed {
		t.Fatalf("the engine was started again past the limit: %#v", status)
	}
}

func TestAStopCancelsTheRestartOfACrashedEngine(t *testing.T) {
	supervisor := startCrashTestSupervisor(t, []time.Duration{time.Second})
	crash(t, supervisor)
	failed := waitStatus(t, supervisor, 10*time.Second, func(status Status) bool { return status.State == StateFailed })
	if !strings.Contains(failed.Error, "restarting in 1s") {
		t.Fatalf("failed status = %#v", failed)
	}
	if status, err := supervisor.Stop(context.Background(), "managed"); err != nil || status.State != StateStopped {
		t.Fatalf("stop = %#v, %v", status, err)
	}
	time.Sleep(1500 * time.Millisecond)
	if status, _ := supervisor.Status(context.Background(), "managed"); status.State != StateStopped {
		t.Fatalf("the engine was started again after a stop: %#v", status)
	}
}
