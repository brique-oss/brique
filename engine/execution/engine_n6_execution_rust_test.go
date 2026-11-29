/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/security/secadmin"
)

var (
	rustWarmOnce sync.Once
	rustWarmErr  error
	rustWarmLog  []byte
)

// requireCargo skips without cargo and builds the sandbox wrapper once in the shared target
// directory, so that the engine's own build of it takes a second instead of a cold compile
// longer than a test waits for an answer.
func requireCargo(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("cargo"); err != nil {
		t.Skipf("cargo unavailable: %v", err)
	}
	rustWarmOnce.Do(func() {
		_, file, _, _ := runtime.Caller(0)
		source := filepath.Join(filepath.Dir(filepath.Dir(file)), "sandbox", "n6_execution", "root", "workspace", "code", "sandbox_rust")
		cmd := exec.Command("cargo", "build", "--release", "--quiet", "--locked",
			"--target-dir", filepath.Join(os.TempDir(), "brique-n6-execution-rust-target"))
		cmd.Dir = source
		rustWarmLog, rustWarmErr = cmd.CombinedOutput()
	})
	if rustWarmErr != nil {
		t.Fatalf("build the Rust sandbox wrapper: %v\n%s", rustWarmErr, rustWarmLog)
	}
}

// callRustCap is callN6ExecutionUserCap for a capacity that says running before it answers:
// the running responses are skipped, and counted.
func callRustCap(t *testing.T, h *engineN6ExecutionHarness, intentionID, capName string, params map[string]any) (circulation.Response, int) {
	t.Helper()
	sendToN6ExecutionContext(t, h, n6ExecutionWorkspaceID, mkEngineN6ExecutionIntention(
		intentionID, n6ExecutionWorkspaceID, capName, circulation.ValueTypeUser, params))
	running := 0
	for {
		msg := recvEngineN6ExecutionMsg(t, h.sinkCh, intentionID+" response")
		if msg.Kind != circulation.ValueKindResponse {
			t.Fatalf("%s kind=%q want response", intentionID, msg.Kind)
		}
		if msg.Response.Status != circulation.ValueStatusRunning {
			return msg.Response, running
		}
		running++
	}
}

// The Rust wrapper runtime (templates/instance/wrapper/rust) against the real engine: built by
// its declared command, launched, ready, serving a capacity, its process environment, a public
// error, and a call it makes through the engine to another wrapper.
func TestEngine_N6_EXEC_RustWrapperBuildRunAndCall(t *testing.T) {
	requireCargo(t)
	h := newEngineN6ExecutionHarness(t)

	echo := callN6ExecutionUserCap(t, h, n6ExecutionWorkspaceID, "n6-exec-rust-echo", "sandbox.rust.echo", map[string]any{
		"message": "hello-rust",
	})
	if echo.Status != circulation.ValueStatusOK {
		t.Fatalf("rust echo status=%q payload=%#v error=%#v", echo.Status, echo.Payload, echo.Error)
	}
	payload := mustExecutionPayloadMap(t, echo.Payload)
	if payload["echo"] != "hello-rust" || payload["handled_by"] != "sandbox_rust.echo" {
		t.Fatalf("rust echo payload=%#v", payload)
	}
	if _, err := os.Stat(wrapperBuildArtifactPath(h, "sandbox_rust", "sandbox_rust")); err != nil {
		t.Fatalf("rust wrapper artifact: %v", err)
	}
	state := mustExecutionPayloadMap(t, callN6ExecutionReadState(t, h, n6ExecutionWorkspaceID, "n6-exec-rust-state").Payload)
	snapshot := wrapperSnapshotByName(t, state, "sandbox_rust")
	if ready, _ := snapshot[circulation.KeyReady].(bool); !ready || snapshot[circulation.KeyProcState] != "running" {
		t.Fatalf("sandbox_rust snapshot=%#v want ready and running", snapshot)
	}

	info := callN6ExecutionUserCap(t, h, n6ExecutionWorkspaceID, "n6-exec-rust-info", "sandbox.rust.runtime.info", map[string]any{})
	if info.Status != circulation.ValueStatusOK {
		t.Fatalf("rust runtime info status=%q error=%#v", info.Status, info.Error)
	}
	infoPayload := mustExecutionPayloadMap(t, info.Payload)
	if infoPayload["wrapper_name"] != "sandbox_rust" || infoPayload["ctx_id"] != n6ExecutionWorkspaceID {
		t.Fatalf("rust runtime info=%#v", infoPayload)
	}
	for key, want := range map[string]string{
		"cwd":               wrapperBuildPath(h, "sandbox_rust"),
		"wrapper_src_dir":   wrapperSourcePath(h, "sandbox_rust"),
		"wrapper_build_dir": wrapperBuildPath(h, "sandbox_rust"),
		"workdir_env":       wrapperWorkPath(h, "sandbox_rust"),
	} {
		if got, _ := infoPayload[key].(string); canonicalPath(got) != want {
			t.Fatalf("rust runtime info %s=%q want %q", key, got, want)
		}
	}

	refused := callN6ExecutionUserCap(t, h, n6ExecutionWorkspaceID, "n6-exec-rust-refuse", "sandbox.rust.refuse", map[string]any{})
	if refused.Status != circulation.ValueStatusError || refused.Error == nil || refused.Error.Code != "invalid" {
		t.Fatalf("rust refusal status=%q error=%#v", refused.Status, refused.Error)
	}

	call, running := callRustCap(t, h, "n6-exec-rust-call-cpp", "sandbox.rust.call.cpp", map[string]any{
		"message": "rust-to-cpp",
	})
	if running != 1 {
		t.Fatalf("the running response of the Rust wrapper reached the caller %d times, want 1", running)
	}
	if call.Status != circulation.ValueStatusOK {
		t.Fatalf("rust call cpp status=%q payload=%#v error=%#v", call.Status, call.Payload, call.Error)
	}
	remote := mustExecutionPayloadMap(t, mustExecutionPayloadMap(t, call.Payload)["remote_payload"])
	if remote["echo"] != "rust-to-cpp" || remote["handled_by"] != "sandbox_cpp.echo" {
		t.Fatalf("rust call cpp remote payload=%#v", remote)
	}
}

// A restricted Rust wrapper acts as its principal: the engine launches it with the secret
// in its URL, and the call it makes is decided by the grants of local.sandbox_rust.
func TestEngine_N6_EXEC_RestrictedRustWrapperActsAsItsPrincipal(t *testing.T) {
	requireCargo(t)
	setup := func(grants ...string) func(*secadmin.Dir) {
		return func(d *secadmin.Dir) {
			if err := d.PrincipalAdd("local.sandbox_rust", "local", ""); err != nil {
				t.Fatal(err)
			}
			for _, target := range grants {
				if _, err := d.GrantAdd("local.sandbox_rust", "call", []string{target}, nil); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := d.GrantAdd("local.sandbox_rust", "read", []string{"/root/nowhere"}, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	const callee = n6ExecutionWorkspaceID + "#capacity:sandbox.cpp.echo"

	t.Run("granted", func(t *testing.T) {
		e := startCallerRightsEngineAs(t, "required", setup(callee))
		resp, _ := callRustCap(t, e.h, "n6-restricted-rust-granted", "sandbox.rust.call.cpp",
			map[string]any{"message": "from-a-restricted-rust-wrapper"})
		if resp.Status != circulation.ValueStatusOK {
			t.Fatalf("status=%q error=%#v payload=%#v", resp.Status, resp.Error, resp.Payload)
		}
		remote := mustExecutionPayloadMap(t, mustExecutionPayloadMap(t, resp.Payload)["remote_payload"])
		if remote["echo"] != "from-a-restricted-rust-wrapper" {
			t.Fatalf("the granted call was not served: %#v", remote)
		}
	})

	t.Run("not granted", func(t *testing.T) {
		e := startCallerRightsEngineAs(t, "required", setup())
		resp, _ := callRustCap(t, e.h, "n6-restricted-rust-denied", "sandbox.rust.call.cpp",
			map[string]any{"message": "from-a-restricted-rust-wrapper"})
		if resp.Status == circulation.ValueStatusOK {
			t.Fatalf("a restricted Rust wrapper made a call its principal does not hold: %#v", resp.Payload)
		}
	})
}

// setRustWrapperEnv adds variables to the environment the engine gives the Rust wrapper.
func setRustWrapperEnv(t *testing.T, rootDir string, env map[string]string) {
	t.Helper()
	ctxPath := filepath.Join(rootDir, "workspace", "context.json")
	raw, err := os.ReadFile(ctxPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	wrappers := doc["brique"].(map[string]any)["engine_config"].(map[string]any)["execution"].(map[string]any)["wrappers"].([]any)
	for _, item := range wrappers {
		wrapper := item.(map[string]any)
		if wrapper["wrapper_name"] != "sandbox_rust" {
			continue
		}
		run := wrapper["run"].(map[string]any)
		vars, _ := run["env"].(map[string]any)
		for key, value := range env {
			vars[key] = value
		}
	}
	out, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(ctxPath, out, 0o644); err != nil {
		t.Fatal(err)
	}
}

func sendRustToCpp(t *testing.T, h *engineN6ExecutionHarness, id string, size int, form string) map[string]any {
	t.Helper()
	resp, _ := callRustCap(t, h, id, "sandbox.rust.send.cpp", map[string]any{"size": size})
	if resp.Status != circulation.ValueStatusOK {
		t.Fatalf("%s status=%q error=%#v payload=%#v", id, resp.Status, resp.Error, resp.Payload)
	}
	payload := mustExecutionPayloadMap(t, resp.Payload)
	if payload["form"] != form {
		t.Fatalf("%s: sent as %v, want %s", id, payload["form"], form)
	}
	if payload["same"] != true || payload["received"] != float64(size) {
		t.Fatalf("%s: the C++ wrapper did not receive the message the Rust wrapper sent: %#v", id, payload)
	}
	return payload
}

func transitEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// A value too large to stay inline goes from the Rust wrapper to the C++ wrapper of the same instance as a file of the shared
// context tree, which the C++ wrapper reads and deletes.
func TestEngine_N6_EXEC_RustTransitFileToCpp(t *testing.T) {
	requireCargo(t)
	h := newEngineN6ExecutionHarness(t)
	sendRustToCpp(t, h, "n6-exec-rust-small", 1000, "inline")
	sendRustToCpp(t, h, "n6-exec-rust-file", 70000, "file")
	transit := filepath.Join(h.rootDir, "workspace", "tmp", "wrapper_sandbox_rust", "transit")
	if left := transitEntries(t, transit); len(left) != 0 {
		t.Fatalf("transit files left behind: %v", left)
	}
}

// Above BRIQUE_TRANSIT_MAX_BYTES the value travels as a transient Matter: created in the engine, uploaded through its HTTP
// lease by the Rust wrapper, downloaded and guarded-deleted by the C++ wrapper.
func TestEngine_N6_EXEC_RustTransitTransientMatterToCpp(t *testing.T) {
	requireCargo(t)
	rootDir := copyN6ExecutionSandboxRoot(t)
	patchN6ExecutionSandboxForRuntime(t, rootDir)
	setRustWrapperEnv(t, rootDir, map[string]string{"BRIQUE_TRANSIT_MAX_BYTES": "1000"})
	h := startEngineN6ExecutionHarnessOnRootDir(t, rootDir)
	before := transitEntries(t, filepath.Join(rootDir, "workspace", "matter"))
	sendRustToCpp(t, h, "n6-exec-rust-matter", 70000, "matter")
	after := transitEntries(t, filepath.Join(rootDir, "workspace", "matter"))
	if len(after) != len(before) {
		t.Fatalf("the transient Matter was not deleted: before %v after %v", before, after)
	}
}

// The Matter client of the Rust runtime against the engine: create, read, guarded update and write, a journal appended to under
// its line count and read back, stat, exists and delete.
func TestEngine_N6_EXEC_RustMatterClient(t *testing.T) {
	requireCargo(t)
	h := newEngineN6ExecutionHarness(t)
	resp, _ := callRustCap(t, h, "n6-exec-rust-notes", "sandbox.rust.notes", map[string]any{"suffix": "a"})
	if resp.Status != circulation.ValueStatusOK {
		t.Fatalf("status=%q error=%#v payload=%#v", resp.Status, resp.Error, resp.Payload)
	}
	payload := mustExecutionPayloadMap(t, resp.Payload)
	want := map[string]any{"count": float64(2), "stale_refused": true, "appended": float64(2), "behind_refused": true,
		"stat_lines": float64(2), "existed": true, "exists_after_delete": false}
	for key, value := range want {
		if payload[key] != value {
			t.Fatalf("%s=%#v want %#v (payload %#v)", key, payload[key], value, payload)
		}
	}
	lines := mustExecutionPayloadArray(t, payload["lines"])
	if len(lines) != 2 || mustExecutionPayloadMap(t, lines[1])["text"] != "<é & €>" {
		t.Fatalf("journal lines=%#v", lines)
	}
}
