/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/security/catalog"
	"brique_engine/engine/security/manager"
	"brique_engine/engine/security/secadmin"
	"brique_engine/engine/security/trust"
)

// Exercise the real engine, the common model configuration and the two SDK wrappers
// with fixtures for every configured protocol. No external provider or real API key is used.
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

	for _, language := range []string{"rust", "python"} {
		t.Run(language, func(t *testing.T) { testLLMCoreSDK(t, template, target, venv, language) })
	}
}

func testLLMCoreSDK(t *testing.T, template, target, venv, language string) {
	t.Helper()
	wrapper := "llm_core_" + language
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
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request map[string]any
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			http.Error(w, "unexpected body", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/chat/completions" {
			effort, explicitEffort := request["reasoning_effort"]
			expectedModel := (request["model"] == "gpt-5.4" && effort == "low") ||
				(request["model"] == "local-model-high" && !explicitEffort)
			if r.Header.Get("Authorization") != "" || r.Header.Get("x-api-key") != "" || !expectedModel ||
				request["temperature"] != 0.2 || request["tools"] == nil ||
				(request["max_tokens"] != 8.0 && request["max_completion_tokens"] != 8.0) {
				http.Error(w, "compatible endpoint lost its model, options, or anonymous identity", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "chat_fixture", "object": "chat.completion", "created": 123, "model": request["model"],
				"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
					"message": map[string]any{"role": "assistant", "content": "local answer"}}},
			})
			return
		}
		if r.URL.Path == "/v1/responses" {
			reasoning, _ := request["reasoning"].(map[string]any)
			output, _ := request["text"].(map[string]any)
			format, _ := output["format"].(map[string]any)
			include, _ := request["include"].([]any)
			_, hasTemperature := request["temperature"]
			_, hasTopP := request["top_p"]
			if r.Header.Get("Authorization") != "" || request["model"] != "o3" || request["max_output_tokens"] != 128.0 ||
				reasoning["effort"] != "low" || format["type"] != "json_schema" || request["tools"] == nil ||
				request["store"] != false || !slices.Contains(include, "reasoning.encrypted_content") || hasTemperature || hasTopP {
				http.Error(w, "Responses options or endpoint were lost", http.StatusBadRequest)
				return
			}
			items, _ := request["input"].([]any)
			var replayed, toolOutput bool
			for _, item := range items {
				block, _ := item.(map[string]any)
				switch block["type"] {
				case "reasoning":
					replayed = block["id"] == "rs_fixture" && block["encrypted_content"] == "sealed-fixture"
				case "function_call_output":
					toolOutput = block["call_id"] == "call_fixture" && block["output"] == "done"
				}
			}
			blocks := []map[string]any{
				{"type": "reasoning", "id": "rs_fixture", "encrypted_content": "sealed-fixture", "summary": []any{}},
				{"type": "function_call", "id": "fc_fixture", "call_id": "call_fixture", "name": "t", "arguments": "{}"},
			}
			if toolOutput {
				if !replayed {
					http.Error(w, "opaque Responses block was lost", http.StatusBadRequest)
					return
				}
				blocks = []map[string]any{{"type": "message", "id": "msg_fixture", "role": "assistant", "status": "completed",
					"content": []map[string]any{{"type": "output_text", "text": `{"ok":true}`, "annotations": []any{}}}}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": "resp_fixture", "object": "response", "model": request["model"], "created_at": 123,
				"status": "completed", "output": blocks, "usage": map[string]any{
					"input_tokens": 7, "output_tokens": 3, "total_tokens": 10,
					"input_tokens_details": map[string]any{"cached_tokens": 2},
				},
			})
			return
		}
		if r.Header.Get("x-api-key") != "loopback-fixture" {
			http.Error(w, "unexpected authentication", http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/v1/messages/count_tokens" {
			_ = json.NewEncoder(w).Encode(map[string]any{"input_tokens": 25})
			return
		}
		if r.URL.Path != "/v1/messages" {
			http.Error(w, "wrong destination", http.StatusNotFound)
			return
		}
		switch request["model"] {
		case "claude-haiku-5-5":
			_, hasTemperature := request["temperature"]
			_, hasTopP := request["top_p"]
			if hasTemperature || hasTopP {
				http.Error(w, "model requires default sampling", http.StatusBadRequest)
				return
			}
		case "claude-haiku-4-5-20251001":
			if request["temperature"] != 0.0 || request["top_p"] != 0.9 {
				http.Error(w, "supported sampling parameters were lost", http.StatusBadRequest)
				return
			}
		}
		if request["model"] == "claude-sonnet-4-6" {
			output, _ := request["output_config"].(map[string]any)
			if output["effort"] != "low" {
				http.Error(w, "configured effort was lost", http.StatusBadRequest)
				return
			}
		}
		content := []map[string]any{{"type": "text", "text": "loopback answer"}}
		stop := "end_turn"
		if request["tools"] != nil {
			messages := request["messages"].([]any)
			last := messages[len(messages)-1].(map[string]any)
			if _, firstTurn := last["content"].(string); firstTurn {
				stop = "tool_use"
				content = []map[string]any{
					{"type": "thinking", "thinking": "fixture thinking", "signature": "fixture-signature"},
					{"type": "tool_use", "id": "tool_first", "name": "t", "input": map[string]any{}},
					{"type": "tool_use", "id": "tool_second", "name": "t", "input": map[string]any{}},
				}
			} else {
				blocks := messages[len(messages)-2].(map[string]any)["content"].([]any)
				if blocks[0].(map[string]any)["signature"] != "fixture-signature" {
					http.Error(w, "thinking block was lost", http.StatusBadRequest)
					return
				}
				output, _ := request["output_config"].(map[string]any)
				if format, _ := output["format"].(map[string]any); format["type"] != "json_schema" {
					http.Error(w, "output schema was lost", http.StatusBadRequest)
					return
				}
				content = []map[string]any{{"type": "text", "text": `{"ok":true}`}}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_fixture", "type": "message", "role": "assistant", "model": request["model"], "content": content,
			"stop_reason": stop, "stop_sequence": nil, "usage": map[string]any{"input_tokens": 5, "output_tokens": 2, "cache_read_input_tokens": 3},
		})
	}))
	defer fixture.Close()
	endpoint := fixture.URL + "/v1"
	connection := map[string]any{"base_url": endpoint, "protocol": "anthropic", "authentication": "api_key"}
	modelSettings := func(model string) map[string]any {
		return map[string]any{"default_provider": "anthropic", "providers": map[string]any{
			"anthropic":        map[string]any{"connection": connection, "levels": map[string]any{"fast": map[string]any{"model": model}}},
			"mistral":          map[string]any{"connection": connection, "levels": map[string]any{"standard": map[string]any{"model": "claude-sonnet-4-6", "effort": "low"}}},
			"fixture-provider": map[string]any{"connection": connection, "levels": map[string]any{}},
			"fixture-no-key":   map[string]any{"connection": connection, "levels": map[string]any{}},
			"openai":           map[string]any{"levels": map[string]any{"fast": map[string]any{"model": "old-model"}}},
			"local-model-server": map[string]any{"connection": map[string]any{
				"base_url": endpoint, "protocol": "openai-chat", "authentication": "none",
			}, "levels": map[string]any{}},
			"responses-fixture": map[string]any{"connection": map[string]any{
				"base_url": endpoint, "protocol": "openai-responses", "authentication": "none",
			}, "levels": map[string]any{}},
		}}
	}
	editJSON(t, filepath.Join(llmDir, "matter", "model_configuration.json"), func(doc map[string]any) {
		clear(doc)
		for key, value := range modelSettings("before") {
			doc[key] = value
		}
	})
	patchN6ExecutionContextForRuntime(t, filepath.Join(llmDir, "context.json"), "", false)
	linkN6RustTarget(t, llmDir, "llm_core_rust", target)
	if language == "python" {
		for _, name := range []string{"infer.request", "infer.resolve", "infer.configured", "tokens.count"} {
			editJSON(t, filepath.Join(llmDir, "capacity", name+".json"), func(doc map[string]any) {
				brique := doc["brique"].(map[string]any)
				brique["wrapper"], brique["kind"], brique["lang"] = wrapper, "interpreted", "python"
			})
		}
	}

	setRootWrapperAuth(t, rootDir, "required")
	security := &secadmin.Dir{Root: filepath.Join(t.TempDir(), "machine"), PolicyRoot: filepath.Join(instance, "security")}
	if err := os.MkdirAll(security.PolicyRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	access, err := os.ReadFile(filepath.Join(template, "security", "access.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(security.SourcePath(), access, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := security.Init(secadmin.InitOptions{InstanceID: "llm-test"}); err != nil {
		t.Fatal(err)
	}
	for _, provider := range []string{"anthropic", "mistral", "fixture-provider"} {
		digest := sha256.Sum256([]byte(provider + "\nanthropic\n" + endpoint))
		name := fmt.Sprintf("llm-%x", digest[:24])
		if _, err := security.SecretAdd(name, []byte("loopback-fixture")); err != nil {
			t.Fatal(err)
		}
		if err := security.SecretAllow(name, wrapper); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := security.Apply(secadmin.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	registry := junction.NewContextCommRegistry()
	registry.SetMachineDirectory(security.Root)
	policyCatalog := trust.Catalog{Capabilities: map[string][]string{}, ResourceActions: catalog.ResourceActions()}
	securityManager, err := manager.Start(manager.Options{SecurityDirectory: security.Root,
		RequireReadOnlyKeyFiles: true}, policyCatalog, registry)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = securityManager.Close() })
	h := startEngineN6ExecutionHarnessWithRegistry(t, rootDir, registry)
	const llm = "/root/llm"
	callFamily := func(id, capacity, family string, params map[string]any) circulation.Response {
		t.Helper()
		sendToN6ExecutionContext(t, h, llm, mkEngineN6ExecutionIntention(id, llm, capacity, family, params))
		for {
			msg := recvEngineN6ExecutionMsgTimeout(t, h.sinkCh, id+" response", timeoutForLLMCore)
			if msg.Kind == circulation.ValueKindResponse && msg.Response.Status != circulation.ValueStatusRunning {
				return msg.Response
			}
		}
	}
	call := func(id, capacity string, params map[string]any) circulation.Response {
		t.Helper()
		return callFamily(id, capacity, circulation.ValueTypeUser, params)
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

	for _, model := range []string{"claude-haiku-4-5-20251001", "claude-haiku-5-5"} {
		request := plain("anthropic")
		request["model"] = model
		parameters := request["parameters"].(map[string]any)
		parameters["temperature"], parameters["top_p"] = 0.0, 0.9
		answer := call("sampling-"+model, "infer", map[string]any{"provider": "anthropic", "request": request})
		if answer.Status != circulation.ValueStatusOK {
			t.Fatalf("sampling for %s: %+v error=%+v", model, answer, answer.Error)
		}
	}

	for _, provider := range []string{"anthropic", "mistral", "fixture-provider"} {
		request := withTools(provider)
		request["output"] = map[string]any{"format": "json_schema", "schema": map[string]any{"type": "object"}}
		first := call("tools-"+provider, "infer", map[string]any{"provider": provider, "request": request})
		if first.Status != "ok" {
			t.Fatalf("%s first tool turn: %+v error=%+v", provider, first, first.Error)
		}
		answer := mustExecutionPayloadMap(t, first.Payload["response"])
		usage := mustExecutionPayloadMap(t, answer["usage"])
		if fmt.Sprint(usage["cached_input_tokens"]) != "3" {
			t.Fatalf("%s lost cache usage: %+v", provider, usage)
		}
		output := mustExecutionPayloadMap(t, answer["output"])
		blocks, _ := output["assistant_content"].([]any)
		if len(blocks) != 3 || mustExecutionPayloadMap(t, blocks[0])["provider"] != provider {
			t.Fatalf("%s invalid tool output: %+v", provider, output)
		}
		request["messages"] = append(request["messages"].([]any), map[string]any{"role": "assistant", "content": blocks},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "tool_result", "call_id": "tool_first", "content": "first"},
				map[string]any{"type": "tool_result", "call_id": "tool_second", "content": "second"},
			}})
		second := call("continued-"+provider, "infer", map[string]any{"provider": provider, "request": request})
		if second.Status != "ok" {
			t.Fatalf("%s follow-up: %+v error=%+v", provider, second, second.Error)
		}
		answer = mustExecutionPayloadMap(t, second.Payload["response"])
		output = mustExecutionPayloadMap(t, answer["output"])
		if mustExecutionPayloadMap(t, output["content"])["ok"] != true {
			t.Fatalf("%s wrong structured output: %+v", provider, output)
		}
	}
	local := withTools("local-model-server")
	local["model"] = "gpt-5.4"
	local["requirements"] = map[string]any{"reasoning": "low"}
	local["parameters"].(map[string]any)["temperature"] = 0.2
	localAnswer := call("local-model-server", "infer", map[string]any{"provider": "local-model-server", "request": local})
	if localAnswer.Status != "ok" {
		t.Fatalf("anonymous compatible endpoint: %+v error=%+v", localAnswer, localAnswer.Error)
	}
	localResponse := mustExecutionPayloadMap(t, localAnswer.Payload["response"])
	if mustExecutionPayloadMap(t, localResponse["output"])["content"] != "local answer" {
		t.Fatalf("unexpected compatible endpoint answer: %+v", localResponse)
	}
	local["model"] = "local-model-high"
	delete(local, "requirements")
	aliasAnswer := call("literal-model-name", "infer", map[string]any{"provider": "local-model-server", "request": local})
	if aliasAnswer.Status != circulation.ValueStatusOK {
		t.Fatalf("compatible endpoint with a literal model name: %+v error=%+v", aliasAnswer, aliasAnswer.Error)
	}
	responses := withTools("responses-fixture")
	responses["model"] = "o3"
	responses["requirements"] = map[string]any{"reasoning": "low"}
	responses["parameters"] = map[string]any{"max_output_tokens": 128, "temperature": 0.2, "top_p": 0.9}
	responses["output"] = map[string]any{"format": "json_schema", "schema": map[string]any{
		"type": "object", "properties": map[string]any{"ok": map[string]any{"type": "boolean"}},
		"required": []string{"ok"}, "additionalProperties": false,
	}}
	first := call("responses-first", "infer", map[string]any{"provider": "responses-fixture", "request": responses})
	if first.Status != circulation.ValueStatusOK {
		t.Fatalf("Responses first turn: %+v error=%+v", first, first.Error)
	}
	firstResponse := mustExecutionPayloadMap(t, first.Payload["response"])
	if usage := mustExecutionPayloadMap(t, firstResponse["usage"]); fmt.Sprint(usage["cached_input_tokens"]) != "2" {
		t.Fatalf("Responses lost reported cache usage: %+v", usage)
	}
	firstOutput := mustExecutionPayloadMap(t, firstResponse["output"])
	blocks, _ := firstOutput["assistant_content"].([]any)
	if len(blocks) != 2 || mustExecutionPayloadMap(t, blocks[0])["provider"] != "responses-fixture" {
		t.Fatalf("invalid Responses tool output: %+v", firstOutput)
	}
	responses["messages"] = append(responses["messages"].([]any), map[string]any{"role": "assistant", "content": blocks},
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "call_id": "call_fixture", "content": "done"}}})
	second := call("responses-follow-up", "infer", map[string]any{"provider": "responses-fixture", "request": responses})
	if second.Status != circulation.ValueStatusOK {
		t.Fatalf("Responses follow-up: %+v error=%+v", second, second.Error)
	}
	secondOutput := mustExecutionPayloadMap(t, mustExecutionPayloadMap(t, second.Payload["response"])["output"])
	if mustExecutionPayloadMap(t, secondOutput["content"])["ok"] != true {
		t.Fatalf("wrong Responses structured output: %+v", secondOutput)
	}
	count := call("tokens", "tokens.count", map[string]any{"request": plain("anthropic")})
	if count.Status != "ok" || fmt.Sprint(count.Payload["input_tokens"]) != "25" {
		t.Fatalf("provider token count: %+v", count)
	}
	for _, provider := range []string{"openai", "scaleway"} {
		failure := problem(call("noendpoint-"+provider, "infer", map[string]any{"provider": provider, "request": withTools(provider)}))
		if details := mustExecutionPayloadMap(t, failure["details"]); details["reason"] != "missing_connection" || details["provider"] != provider {
			t.Fatalf("%s unexpected diagnostic: %v", provider, failure)
		}
	}
	missing := problem(call("nokey", "infer", map[string]any{
		"provider": "fixture-no-key", "request": plain("fixture-no-key"),
	}))
	if details := mustExecutionPayloadMap(t, missing["details"]); details["reason"] != "missing_authentication" {
		t.Fatalf("configured endpoint without a key: %v", missing)
	}

	state := mustExecutionPayloadMap(t, callN6ExecutionReadState(t, h, llm, "llm-core-state").Payload)
	if ready, _ := wrapperSnapshotByName(t, state, wrapper)[circulation.KeyReady].(bool); !ready {
		t.Fatalf("%s did not run: %#v", wrapper, wrapperSnapshotByName(t, state, wrapper))
	}

	route := func(id, model string) {
		t.Helper()
		response := call(id, "infer.resolve", nil)
		if response.Status != "ok" || response.Payload["provider"] != "anthropic" ||
			response.Payload["level"] != "fast" || response.Payload["model"] != model {
			t.Fatalf("configured route: %+v error=%+v", response, response.Error)
		}
	}
	route("before-write", "before")
	written := callFamily("write-model-configuration", "matter.write", circulation.ValueTypeMatter,
		map[string]any{"matter_id": "model_configuration", "data": modelSettings("after")})
	if written.Status != "ok" {
		t.Fatalf("write model configuration: %+v error=%+v", written, written.Error)
	}
	route("after-write", "before")
	restarted := callFamily("restart-config-wrapper", "wrapper.restart", circulation.ValueTypeExecution, map[string]any{"name": wrapper})
	if restarted.Status != "ok" {
		t.Fatalf("restart model configuration wrapper: %+v error=%+v", restarted, restarted.Error)
	}
	route("after-restart", "after")

	request := plain("mistral")
	delete(request, "model")
	delete(request, "provider")
	request["messages"] = []any{map[string]any{"role": "user", "content": strings.Repeat("x", 96<<10)}}
	successful := call("configured-success", "infer", map[string]any{"request": request, "provider": "mistral", "level": "standard"})
	if successful.Status != "ok" {
		t.Fatalf("configured inference: %+v error=%+v", successful, successful.Error)
	}
	answer := mustExecutionPayloadMap(t, successful.Payload["response"])
	if mustExecutionPayloadMap(t, answer["output"])["content"] != "loopback answer" ||
		mustExecutionPayloadMap(t, answer["resolved"])["model"] != "claude-sonnet-4-6" {
		t.Fatalf("configured inference answer: %+v", answer)
	}
	failure := problem(call("unknown-level", "infer", map[string]any{"request": map[string]any{}, "level": "deep"}))
	if details, _ := failure["details"].(map[string]any); details["reason"] != "model_level_unavailable" {
		t.Fatalf("missing level: %v", failure)
	}
	// Changing just the base URL in the Matter does not authorize the old key there.
	connection["base_url"] = endpoint + "/moved"
	written = callFamily("move-endpoint", "matter.write", circulation.ValueTypeMatter,
		map[string]any{"matter_id": "model_configuration", "data": modelSettings("after")})
	if written.Status != "ok" {
		t.Fatalf("write changed endpoint: %+v", written)
	}
	restarted = callFamily("restart-moved-endpoint", "wrapper.restart", circulation.ValueTypeExecution, map[string]any{"name": wrapper})
	if restarted.Status != "ok" {
		t.Fatalf("restart with changed endpoint: %+v", restarted)
	}
	failure = problem(call("credential-for-old-endpoint", "infer", map[string]any{"provider": "anthropic", "request": plain("anthropic")}))
	if details := mustExecutionPayloadMap(t, failure["details"]); details["reason"] != "missing_authentication" {
		t.Fatalf("moved endpoint: %v", failure)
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
