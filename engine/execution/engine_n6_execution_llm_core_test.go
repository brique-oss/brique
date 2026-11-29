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
	"strings"
	"testing"
	"time"

	"brique_engine/engine/circulation"
)

// The LLM capacities of the instance template exist twice, in llm_core_python and llm_core_rust, and a capacity runs in the
// wrapper its descriptor names. With some capacities moved to Rust and the others left in Python, the router `infer` (a DSL
// capacity) calls each of them through the real engine: the two implementations must answer alike. No provider is reached:
// a request with native tools is refused by an unqualified provider before any network call (a typed error), and a provider
// without its key fails before any call (a generic failure).
//
// It needs cargo and a Python venv with the wrapper's dependencies (httpx): BRIQUE_TEST_LLM_VENV=<venv dir>.
func TestEngine_N6_EXEC_LLMCoreAnswersAlikeInPythonAndRust(t *testing.T) {
	requireCargo(t)
	venv := strings.TrimSpace(os.Getenv("BRIQUE_TEST_LLM_VENV"))
	if venv == "" {
		t.Skip("BRIQUE_TEST_LLM_VENV (a venv with httpx) is not set")
	}
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("MISTRAL_API_KEY", "")
	t.Setenv("SCW_SECRET_KEY", "")

	_, file, _, _ := runtime.Caller(0)
	repo := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	template := filepath.Join(repo, "templates", "instance")
	llmSource := filepath.Join(template, "root", "llm", "code", "llm_core_rust")
	target := filepath.Join(os.TempDir(), "brique-n6-execution-rust-target")
	warm := exec.Command("cargo", "build", "--release", "--quiet", "--locked", "--target-dir", target)
	warm.Dir = llmSource
	if out, err := warm.CombinedOutput(); err != nil {
		t.Fatalf("build llm_core_rust: %v\n%s", err, out)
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
		brique["children_list"] = append(brique["children_list"].([]any), "llm")
	})
	llmDir := filepath.Join(rootDir, "llm")
	if err := copyDirRecursiveExecution(filepath.Join(template, "root", "llm"), llmDir); err != nil {
		t.Fatal(err)
	}
	patchN6ExecutionContextForRuntime(t, filepath.Join(llmDir, "context.json"), "", false)
	ctxPath := filepath.Join(llmDir, "context.json")
	raw, err := os.ReadFile(ctxPath)
	if err != nil {
		t.Fatal(err)
	}
	patched := strings.Replace(string(raw), `--target-dir \"$BRIQUE_WRAPPER_BUILD_DIR/target\"`, `--target-dir \"`+target+`\"`, 1)
	patched = strings.Replace(patched, `cp \"$BRIQUE_WRAPPER_BUILD_DIR/target/release/llm_core_rust\"`, `cp \"`+target+`/release/llm_core_rust\"`, 1)
	if err := os.WriteFile(ctxPath, []byte(patched), 0o644); err != nil {
		t.Fatal(err)
	}
	// openai and anthropic run in Rust, mistral and scaleway stay in Python: the descriptor alone decides
	for _, name := range []string{"infer.openai", "infer.anthropic"} {
		editJSON(t, filepath.Join(llmDir, "capacity", name+".json"), func(doc map[string]any) {
			brique := doc["brique"].(map[string]any)
			brique["wrapper"], brique["kind"], brique["lang"] = "llm_core_rust", "compiled", "rust"
		})
	}

	h := startEngineN6ExecutionHarnessOnRootDir(t, rootDir)
	const llm = "/root/llm"
	call := func(id, capacity string, params map[string]any) circulation.Response {
		t.Helper()
		sendToN6ExecutionContext(t, h, llm, mkEngineN6ExecutionIntention(id, llm, capacity, circulation.ValueTypeUser, params))
		for {
			msg := recvEngineN6ExecutionMsgTimeout(t, h.sinkCh, id+" response", timeoutForLLMCore)
			if msg.Kind == circulation.ValueKindResponse && msg.Response.Status != circulation.ValueStatusRunning {
				return msg.Response
			}
		}
	}
	withTools := func(provider string) map[string]any {
		return map[string]any{"provider": provider, "model": "m", "parameters": map[string]any{"max_output_tokens": 8},
			"messages": []any{map[string]any{"role": "user", "content": "x"}}, "output": map[string]any{"format": "text"},
			"tools": []any{map[string]any{"name": "t", "input_schema": map[string]any{"type": "object"}}}}
	}
	plain := func(provider string) map[string]any {
		return map[string]any{"provider": provider, "model": "m", "parameters": map[string]any{"max_output_tokens": 8},
			"messages": []any{map[string]any{"role": "user", "content": "x"}}, "output": map[string]any{"format": "text"}}
	}
	problem := func(resp circulation.Response) map[string]any {
		t.Helper()
		if resp.Status != circulation.ValueStatusError || resp.Error == nil {
			t.Fatalf("status=%q payload=%#v, want an error", resp.Status, resp.Payload)
		}
		raw, _ := json.Marshal(resp.Error)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}

	for _, via := range []string{"router", "direct"} {
		ask := func(id, provider string, request map[string]any) map[string]any {
			if via == "router" {
				return problem(call(id+"-"+via, "infer", map[string]any{"provider": provider, "request": request}))
			}
			return problem(call(id+"-"+via, "infer."+provider, map[string]any{"request": request}))
		}
		// the typed refusal of an unqualified provider: Rust (openai) and Python (mistral) answer the same, but the name
		rust, python := ask("tools-openai", "openai", withTools("openai")), ask("tools-mistral", "mistral", withTools("mistral"))
		renamed, _ := json.Marshal(python)
		if same, _ := json.Marshal(rust); string(same) != strings.ReplaceAll(string(renamed), "mistral", "openai") {
			t.Fatalf("%s: Rust answered %s, Python %s", via, same, renamed)
		}
		details, _ := rust["details"].(map[string]any)
		if rust["code"] != "invalid" || details["reason"] != "tools_not_supported" || details["provider"] != "openai" {
			t.Fatalf("%s: typed refusal %v", via, rust)
		}
		// a provider without its key: the same generic failure, each with its own error_id
		rust, python = ask("nokey-anthropic", "anthropic", plain("anthropic")), ask("nokey-scaleway", "scaleway", plain("scaleway"))
		for _, failure := range []map[string]any{rust, python} {
			details, _ := failure["details"].(map[string]any)
			if failure["code"] != "internal" || failure["message"] != "wrapper capacity failed" || details["reason"] != "wrapper_capacity_failed" || details["error_id"] == nil {
				t.Fatalf("%s: generic failure %v (Rust %v, Python %v)", via, failure, rust, python)
			}
		}
	}

	// each implementation ran in its own wrapper, and only the one its descriptors name
	state := mustExecutionPayloadMap(t, callN6ExecutionReadState(t, h, llm, "llm-core-state").Payload)
	for _, name := range []string{"llm_core_rust", "llm_core_python"} {
		if ready, _ := wrapperSnapshotByName(t, state, name)[circulation.KeyReady].(bool); !ready {
			t.Fatalf("%s did not run: %#v", name, wrapperSnapshotByName(t, state, name))
		}
	}
}

const timeoutForLLMCore = 60 * time.Second // the engine builds the Rust wrapper on its first call

func editJSON(t *testing.T, path string, edit func(map[string]any)) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc)
	out, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatal(err)
	}
}
