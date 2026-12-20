//go:build unix

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// buildStopTestEngine builds this engine once for the stop tests.
func buildStopTestEngine(t *testing.T) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), "brique-engine")
	if output, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build engine: %v\n%s", err, output)
	}
	return binary
}

func stopTestRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	content := `{
  "objective":{"name":"root","description":"engine stop test"},
  "functional":{"role":"root"},
  "subjective":{},
  "brique":{
    "children_list":[],"ctx_ext_name":"root","ctx_name":"root","ctx_type":"root","ctx_version":"1",
    "engine_config":{"communication":{"websocket_listener":{"addr":"127.0.0.1:0"}},"execution":{},"reflexive":{},"trace":{}},
    "engine_version":"0.0.1","type":"local"
  }
}`
	if err := os.WriteFile(filepath.Join(root, "context.json"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

// startStopTestEngine starts the engine and returns it with a channel closed once it printed its readiness.
func startStopTestEngine(t *testing.T, binary string, extra ...*os.File) (*exec.Cmd, chan struct{}, string) {
	t.Helper()
	runtimeDirectory, err := os.MkdirTemp("/tmp", "brique-stop-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDirectory) })
	args := []string{"-root_path", stopTestRoot(t), "-runtime_dir", runtimeDirectory, "-websocket_addr", "127.0.0.1:0"}
	if len(extra) != 0 {
		args = append(args, "-supervisor_lifetime_handle", "3")
	}
	command := exec.Command(binary, args...)
	command.ExtraFiles = extra
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill() })
	ready := make(chan struct{})
	go func() {
		scanner := bufio.NewScanner(stdout)
		signalled := false
		for scanner.Scan() {
			if !signalled && strings.HasPrefix(scanner.Text(), "Brique Engine Started") {
				close(ready)
				signalled = true
			}
		}
	}()
	return command, ready, runtimeDirectory
}

func waitExit(t *testing.T, command *exec.Cmd, within time.Duration) int {
	t.Helper()
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	select {
	case err := <-exited:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				t.Fatalf("the engine was ended by the signal %v", status.Signal())
			}
			return exit.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return 0
	case <-time.After(within):
		t.Fatalf("the engine did not exit within %v", within)
		return -1
	}
}

func TestASignalDuringTheStartIsHandledOnceReady(t *testing.T) {
	binary := buildStopTestEngine(t)
	command, ready, runtimeDirectory := startStopTestEngine(t, binary)
	// As soon as the engine published something, as brique-sec does once engine.pid is locked: during the start,
	// where SIGHUP's default action would end the process.
	deadline := time.Now().Add(30 * time.Second)
	for {
		entries, _ := os.ReadDir(runtimeDirectory)
		if len(entries) != 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the engine published nothing")
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-ready:
		t.Skip("the engine was ready before the signal could be sent during its start")
	default:
	}
	if err := command.Process.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		t.Fatal("the engine did not become ready after a SIGHUP during its start")
	}
	if err := command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := waitExit(t, command, 15*time.Second); code != 0 {
		t.Fatalf("a requested stop exited with %d, want 0", code)
	}
}

func TestALostSupervisorStopsTheEngineWithAFailureCode(t *testing.T) {
	binary := buildStopTestEngine(t)
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	command, ready, _ := startStopTestEngine(t, binary, reader)
	_ = reader.Close()
	select {
	case <-ready:
	case <-time.After(30 * time.Second):
		t.Fatal("the engine did not become ready")
	}
	_ = writer.Close()
	if code := waitExit(t, command, 15*time.Second); code != 1 {
		t.Fatalf("a stop forced by the lost supervisor exited with %d, want 1", code)
	}
}
