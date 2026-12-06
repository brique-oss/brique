/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
)

func TestLocalPreparedBuildStartsWithoutCompilingAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test wrapper uses a POSIX script")
	}
	config := compiledCacheCfg()
	wrapper := config[configuration.KeyWrappers].([]any)[0].(map[string]any)
	wrapper[configuration.KeyWrpReadyTO] = 2000
	wrapper[configuration.KeyWrpBuild] = map[string]any{
		configuration.KeyWrpCmd:   []any{"sh", "-c", `printf 'build\n' >> "$BRIQUE_WORKDIR/builds"; cp runtime "$BRIQUE_WRAPPER_BUILD_DIR/w1"`},
		configuration.KeyWrpWatch: []any{"../../library"},
	}
	wrapper[configuration.KeyWrpRun] = map[string]any{configuration.KeyWrpCmd: []any{"./w1"}}
	loop, _, _ := newExecutionLoopHarness(config)
	root := t.TempDir()
	loop.frame.ContextDir = root
	source := filepath.Join(root, "code", "w1")
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "runtime"), []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	watched := filepath.Join(root, "library")
	if err := os.WriteFile(watched, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, _ := loop.getWrapperCfg("w1")
	if err := PrepareLocalWrapperBuild(t.Context(), root, loop.frame.CtxId, cfg, io.Discard); err != nil {
		t.Fatal(err)
	}
	state := loop.frame.Wrappers["w1"]
	t.Cleanup(func() {
		state.Lock()
		pid := state.PID
		state.Unlock()
		loop.killWrapperProc("w1", pid)
	})
	answered := make(chan bool, 1)
	go func() {
		answered <- loop.ensureWrapperReady("w1", circulation.Intention{IntentionID: "first-call"})
	}()
	deadline := time.Now().Add(time.Second)
	for {
		state.Lock()
		if state.PID > 0 && state.GetReadyCh() != nil {
			state.Ready = true
			close(state.GetReadyCh())
			state.ResetReadyCh()
			state.Unlock()
			break
		}
		state.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("the engine did not launch the prepared executable")
		}
		time.Sleep(time.Millisecond)
	}
	if <-answered {
		t.Fatal("the prepared wrapper did not become ready")
	}
	builds, err := os.ReadFile(filepath.Join(root, "tmp", "wrapper_w1", "builds"))
	if err != nil || string(builds) != "build\n" {
		t.Fatalf("the first call rebuilt the wrapper: %q, %v", builds, err)
	}

	if err := os.WriteFile(watched, []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !loop.localPreparedBuildTime(cfg).IsZero() {
		t.Fatal("the build still matched after a watched dependency changed")
	}
	if err := os.WriteFile(watched, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	if loop.localPreparedBuildTime(cfg).IsZero() {
		t.Fatal("the build should match the restored inputs")
	}
	if err := os.Remove(filepath.Join(root, "build", "w1", "w1")); err != nil {
		t.Fatal(err)
	}
	if !loop.localPreparedBuildTime(cfg).IsZero() {
		t.Fatal("the build still matched after the executable was removed")
	}
}
