/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution_test

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"brique_engine/engine/circulation"
)

// The agentic capacities of the instance template exist twice, in agentic_core_python and agentic_core_rust, and a capacity runs in the
// wrapper its descriptor names. With the mailbox and the projection moved to Rust and the rest left in Python, a continuity is created
// (Python), handed a message (Rust), which wakes its run (Python), which reads its mailbox and its projection (Rust): every call between
// the two goes through the real engine. No model is reached: the run asks /root/llm/infer, which this instance does not have, and its
// treatment fails, written in the journal by the Python run, read back by the Rust projection.
//
// It needs cargo and a Python venv with the wrapper's dependencies: BRIQUE_TEST_AGENTIC_VENV, or BRIQUE_TEST_LLM_VENV (<venv dir>).
func TestEngine_N6_EXEC_AgenticCoreServesFromPythonAndRustTogether(t *testing.T) {
	requireCargo(t)
	venv := strings.TrimSpace(os.Getenv("BRIQUE_TEST_AGENTIC_VENV"))
	if venv == "" {
		venv = strings.TrimSpace(os.Getenv("BRIQUE_TEST_LLM_VENV"))
	}
	if venv == "" {
		t.Skip("BRIQUE_TEST_AGENTIC_VENV (a venv for the Python wrapper) is not set")
	}

	_, file, _, _ := runtime.Caller(0)
	repo := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	template := filepath.Join(repo, "templates", "instance")
	source := filepath.Join(template, "root", "agentic", "code", "agentic_core_rust")
	target := filepath.Join(os.TempDir(), "brique-n6-execution-rust-target")
	warm := exec.Command("cargo", "build", "--release", "--quiet", "--locked", "--target-dir", target)
	warm.Dir = source
	if out, err := warm.CombinedOutput(); err != nil {
		t.Fatalf("build agentic_core_rust: %v\n%s", err, out)
	}

	rootDir := copyN6ExecutionSandboxRoot(t)
	patchN6ExecutionSandboxForRuntime(t, rootDir)
	instance := filepath.Dir(rootDir)
	if err := os.Symlink(filepath.Join(template, "wrapper"), filepath.Join(instance, "wrapper")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(instance, "envs", "env1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(venv, filepath.Join(instance, "envs", "env1", "venv")); err != nil {
		t.Fatal(err)
	}
	editJSON(t, filepath.Join(rootDir, "context.json"), func(doc map[string]any) {
		brique := doc["brique"].(map[string]any)
		brique["ctx_type"] = "root" // the venv of the instance is found from the root context
		brique["children_list"] = append(brique["children_list"].([]any), "agentic")
	})
	agenticDir := filepath.Join(rootDir, "agentic")
	if err := copyDirRecursiveExecution(filepath.Join(template, "root", "agentic"), agenticDir); err != nil {
		t.Fatal(err)
	}
	// the Rust crate is built where it is, from the template: its memory capacities and schemas are read from the template tree
	ctxPath := filepath.Join(agenticDir, "context.json")
	patchN6ExecutionContextForRuntime(t, ctxPath, "", false)
	raw, err := os.ReadFile(ctxPath)
	if err != nil {
		t.Fatal(err)
	}
	patched := strings.Replace(string(raw), `--target-dir \"$BRIQUE_WRAPPER_BUILD_DIR/target\"`, `--target-dir \"`+target+`\"`, 1)
	patched = strings.Replace(patched, `cp \"$BRIQUE_WRAPPER_BUILD_DIR/target/release/agentic_core_rust\"`, `cp \"`+target+`/release/agentic_core_rust\"`, 1)
	if err := os.WriteFile(ctxPath, []byte(patched), 0o644); err != nil {
		t.Fatal(err)
	}
	// the mailbox and the projection run in Rust, the rest stays in Python: the descriptor alone decides
	for _, name := range []string{"mailbox.send", "mailbox.read", "mailbox.ack", "mailbox.release", "continuity.project", "continuity.stranded"} {
		editJSON(t, filepath.Join(agenticDir, "capacity", name+".json"), func(doc map[string]any) {
			brique := doc["brique"].(map[string]any)
			brique["wrapper"], brique["kind"], brique["lang"] = "agentic_core_rust", "compiled", "rust"
		})
	}
	// a pilot_definition for the continuity: its model is not reached, /root/llm does not exist here
	pilot := `{"id": "pilot_t", "prompt": "p", "model": {"provider": "fake", "model": "m"}, "parameters": {}, "default_projection": {"limit": 20}, "known_capacities": [], "rules": []}`
	descriptor := fmt.Sprintf(`{"brique": {"kind": "matter", "revision": 1, "substance_framing": "bytes", "substance_mode": "brique", "substance_size_bytes": %d,
		"substance_type": "text"}, "functional": {"format": "json", "schema_ref": "/root/agentic/schema/pilot_definition_data"},
		"objective": {"name": "pilot_t", "type": "pilot_definition", "description": "a pilot of the test"}, "subjective": {}}`, len(pilot))
	for name, text := range map[string]string{"pilot_t.json": pilot, "pilot_t.matter.json": descriptor} {
		if err := os.WriteFile(filepath.Join(agenticDir, "matter", name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	h := startEngineN6ExecutionHarnessOnRootDir(t, rootDir)
	const agentic = "/root/agentic"
	call := func(id, capacity string, params map[string]any) circulation.Response {
		t.Helper()
		sendToN6ExecutionContext(t, h, agentic, mkEngineN6ExecutionIntention(id, agentic, capacity, circulation.ValueTypeUser, params))
		for {
			msg := recvEngineN6ExecutionMsgTimeout(t, h.sinkCh, id+" response", 90*time.Second) // the engine builds the Rust wrapper on its first call
			if msg.Kind == circulation.ValueKindResponse && msg.Response.Status != circulation.ValueStatusRunning {
				return msg.Response
			}
		}
	}
	payload := func(resp circulation.Response) map[string]any {
		t.Helper()
		if resp.Status != circulation.ValueStatusOK {
			raw, _ := json.Marshal(resp.Error)
			t.Fatalf("status=%q error=%s", resp.Status, raw)
		}
		return mustExecutionPayloadMap(t, resp.Payload)
	}

	created := payload(call("create", "continuity.create", map[string]any{"continuity_id": "c1", "initial_intention": "help",
		"pilot_ref": map[string]any{"context": agentic, "matter_id": "pilot_t"}}))
	if created["created"] != true {
		t.Fatalf("continuity.create (Python): %v", created)
	}
	sent := payload(call("send", "mailbox.send", map[string]any{"continuity_id": "c1",
		"message": map[string]any{"id": "m1", "from": "user:1", "kind": "user", "content": "hello"}}))
	if sent["seq"] != float64(2) || sent["wake"] != true {
		t.Fatalf("mailbox.send (Rust): %v", sent)
	}
	// the run (Python) took the message through mailbox.read (Rust), asked a model that is not there, and wrote why in the journal
	deadline := time.Now().Add(90 * time.Second)
	for i := 0; ; i++ {
		view := payload(call(fmt.Sprintf("project-%d", i), "continuity.project", map[string]any{"continuity_id": "c1", "mode": "replace",
			"projection": map[string]any{"include_kinds": []any{"user", "error"}}}))
		messages, _ := view["projection"].(map[string]any)["messages"].([]any)
		failed := false
		for _, m := range messages {
			line, _ := m.(map[string]any)
			content, _ := line["content"].(map[string]any)
			if line["kind"] == "error" && content["event"] == "treatment_failed" && content["message_id"] == "m1" {
				failed = true
			}
		}
		if failed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the run never treated m1: %v", messages)
		}
		time.Sleep(300 * time.Millisecond)
	}
	stranded := payload(call("stranded", "continuity.stranded", map[string]any{"continuity_ids": []any{"c1"}}))
	if stranded["examined"] != float64(1) {
		t.Fatalf("continuity.stranded (Rust): %v", stranded)
	}

	// each implementation ran in its own wrapper, and only the one its descriptors name
	state := mustExecutionPayloadMap(t, callN6ExecutionReadState(t, h, agentic, "agentic-core-state").Payload)
	for _, name := range []string{"agentic_core_rust", "agentic_core_python"} {
		if ready, _ := wrapperSnapshotByName(t, state, name)[circulation.KeyReady].(bool); !ready {
			t.Fatalf("%s did not run: %#v", name, wrapperSnapshotByName(t, state, name))
		}
	}
}
