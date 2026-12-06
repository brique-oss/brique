/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestModelConfigurationWrapperFollowsTheInstanceBinding(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "llm", "capacity", "infer.resolve.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, wrapper := range []string{"llm_core_python", "llm_core_rust"} {
		if err := os.WriteFile(path, []byte(`{"brique":{"wrapper":"`+wrapper+`"}}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := modelConfigurationWrapper(root); err != nil || got != wrapper {
			t.Fatalf("wrapper = %q, want %q (%v)", got, wrapper, err)
		}
	}
}

func TestModelCredentialsGoToEveryInferenceWrapper(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "llm"), 0o755); err != nil {
		t.Fatal(err)
	}
	descriptor := `{"brique":{"engine_config":{"execution":{"wrappers":[{"wrapper_name":"llm_core_python"},{"wrapper_name":"llm_core_rust"}]}}}}`
	if err := os.WriteFile(filepath.Join(root, "llm", "context.json"), []byte(descriptor), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := modelCredentialWrappers(root); err != nil || len(got) != 2 || got[0] != "llm_core_python" || got[1] != "llm_core_rust" {
		t.Fatalf("wrappers = %v (%v), want both inference wrappers", got, err)
	}
}

func TestWebUIEditsInstanceModels(t *testing.T) {
	root, engine := supervisorTestRoot(t), buildSupervisorTestEngine(t)
	store := Store{Directory: filepath.Join(t.TempDir(), "launcher")}
	rootDescriptor := filepath.Join(root, "context.json")
	rawRoot, err := os.ReadFile(rootDescriptor)
	if err != nil {
		t.Fatal(err)
	}
	rawRoot = bytes.Replace(rawRoot, []byte(`"children_list":[]`), []byte(`"children_list":["llm"]`), 1)
	rawRoot = bytes.Replace(rawRoot, []byte(`"communication":{"websocket_listener"`),
		[]byte(`"communication":{"interfaces":[{"name":"launcher","type":"ui","driver":"ws","config":{"path":"/launcher","ingress_enabled":true,"egress_enabled":true}}],"websocket_listener"`), 1)
	if err := os.WriteFile(rootDescriptor, rawRoot, 0600); err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(root, "llm", "matter")
	if err := os.MkdirAll(directory, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "llm", "context.json"),
		[]byte(`{"brique":{"ctx_name":"llm","ctx_version":"1","engine_version":"0.0.1","children_list":[],
			"engine_config":{"communication":{},"execution":{},"reflexive":{},"trace":{}}},
			"objective":{"name":"llm"},"functional":{"role":"child"},"subjective":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add(context.Background(), AddOptions{Alias: "demo", RootPath: root, EnginePath: engine}); err != nil {
		t.Fatal(err)
	}
	runtime, err := os.MkdirTemp("/tmp", "bq-model-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtime) })
	for _, name := range []string{"model_configuration.matter.json", "model_configuration.json"} {
		raw, err := os.ReadFile(filepath.Join("..", "templates", "instance", "root", "llm", "matter", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, name), raw, 0644); err != nil {
			t.Fatal(err)
		}
	}
	ui, err := StartWebUI(WebUIOptions{Store: store, DataDirectory: store.Directory, ControlRuntimeDirectory: runtime})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ui.Close() })
	const path = "/api/instances/demo/models"
	get := func() modelConfigurationView {
		t.Helper()
		response, body := webUIRequest(t, ui, "GET", path, ui.token, nil, "")
		var view modelConfigurationView
		if err := json.Unmarshal([]byte(body), &view); err != nil || response.StatusCode != 200 {
			t.Fatalf("GET: %d %s (%v)", response.StatusCode, body, err)
		}
		return view
	}
	before := get()
	if before.Running || before.Configuration.DefaultLevel != "fast" || before.Configuration.DefaultProvider != "" ||
		before.Configuration.Providers == nil || len(before.Configuration.Providers) != 0 {
		t.Fatalf("unexpected blank configuration: %+v", before)
	}
	update := before
	update.Configuration.DefaultProvider = "mistral"
	mistral := modelProvider{
		Levels:     map[string]modelRoute{"fast": {Model: "operator-model"}},
		Connection: &modelConnection{Protocol: "openai-chat", BaseURL: "https://chat.example.test/v1", Authentication: "api_key"},
	}
	update.Configuration.Providers["mistral"] = mistral
	update.Configuration.Providers["local-server"] = modelProvider{
		Connection: &modelConnection{Protocol: "openai-chat", BaseURL: "http://127.0.0.1:8080/v1", Authentication: "none"},
	}
	raw, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Content-Type": "application/json"}
	missing := strings.Replace(string(raw), `"base_url":"https://chat.example.test/v1"`, `"base_url":""`, 1)
	if response, body := webUIRequest(t, ui, "PUT", path, ui.token, headers, missing); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("provider without a base URL: %d %s", response.StatusCode, body)
	}
	response, body := webUIRequest(t, ui, "PUT", path, ui.token, headers, string(raw))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("PUT: %d %s", response.StatusCode, body)
	}
	after := get()
	if after.Configuration.DefaultProvider != "mistral" || after.Revision == before.Revision || after.Running {
		t.Fatalf("saved model configuration: %+v", after)
	}
	if after.Configuration.Providers["local-server"].Connection.BaseURL != "http://127.0.0.1:8080/v1" {
		t.Fatalf("connection did not round-trip: %+v", after.Configuration)
	}
	// Every inference Wrapper applies the same configuration: a per-Wrapper variant is refused.
	variant := strings.Replace(string(raw), `"providers":`, `"overrides":{"rust":{"default_level":"deep"}},"providers":`, 1)
	if response, _ := webUIRequest(t, ui, "PUT", path, ui.token, headers, variant); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("per-wrapper variant: got %d", response.StatusCode)
	}
	response, _ = webUIRequest(t, ui, "PUT", path, ui.token, headers, string(raw))
	if response.StatusCode != http.StatusConflict {
		t.Fatalf("stale revision: got %d", response.StatusCode)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	supervisor, err := NewSupervisor(SupervisorOptions{Store: store, RuntimeDirectory: runtime, StartTimeout: 15 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	control, err := StartLauncherControl(supervisor, runtime)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = control.Shutdown(stopCtx)
	})
	if _, err := supervisor.Start(ctx, "demo"); err != nil {
		t.Fatal(err)
	}
	online := get()
	if !online.Running || online.Revision != after.Revision {
		t.Fatalf("online revision: %+v", online)
	}
	online.Configuration.Providers["mistral"].Levels["fast"] = modelRoute{Model: "online-model"}
	raw, err = json.Marshal(online)
	if err != nil {
		t.Fatal(err)
	}
	response, body = webUIRequest(t, ui, "PUT", path, ui.token, headers, string(raw))
	if response.StatusCode != http.StatusOK {
		t.Fatalf("online PUT: %d %s", response.StatusCode, body)
	}
	onlineSaved := get()
	if !onlineSaved.Running || onlineSaved.Revision == online.Revision ||
		onlineSaved.Configuration.Providers["mistral"].Levels["fast"].Model != "online-model" {
		t.Fatalf("online save: %+v", onlineSaved)
	}
}

func TestModelConnectionBindsCredentialToTheEndpointAndProtocol(t *testing.T) {
	connection := modelConnection{Protocol: "anthropic", BaseURL: "https://api.example.test/v1", Authentication: "api_key"}
	if err := connection.validate(); err != nil {
		t.Fatal(err)
	}
	name := connection.secretName("example")
	if name == connection.secretName("example-other") {
		t.Fatal("two providers share one credential reference")
	}
	for _, changed := range []modelConnection{
		{Protocol: connection.Protocol, BaseURL: "https://api.example.test/other", Authentication: "api_key"},
		{Protocol: "openai-chat", BaseURL: connection.BaseURL, Authentication: "api_key"},
	} {
		if changed.secretName("example") == name {
			t.Fatal("changing the API or endpoint kept a credential reference")
		}
	}
	connection.BaseURL = "http://api.example.test/v1"
	if connection.validate() == nil {
		t.Fatal("a remote plaintext endpoint was allowed to use an API key")
	}
}

func TestModelsDevPreservesModelIdentifiers(t *testing.T) {
	catalog, err := parseModelCatalog([]byte(`{"test":{"id":"test","name":"Test","api":"https://example.test/v1","npm":"@ai-sdk/openai-compatible","models":{"provider/model-1":{"id":"provider/model-1","name":"Model 1","tool_call":true}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	provider := catalog["test"]
	if provider.choice().Protocol != "openai-chat" || !provider.Models["provider/model-1"].ToolCall {
		t.Fatalf("unexpected catalog entry: %+v", provider)
	}
	if choice := (catalogProvider{ID: "anthropic"}).choice(); choice.API != "" || choice.Protocol != "anthropic" {
		t.Fatalf("catalog entry without an API URL: %+v", choice)
	}
	if _, err := parseModelCatalog([]byte(`{"test":{"id":"test","name":"Test"}}`)); err == nil {
		t.Fatal("an incomplete refresh was accepted")
	}
}

func TestModelCredentialNamesAndStatuses(t *testing.T) {
	custom := &modelConnection{Protocol: "openai-chat", BaseURL: "https://api.example.com/v1", Authentication: "api_key"}
	local := &modelConnection{Protocol: "openai-chat", BaseURL: "http://127.0.0.1:11434/v1", Authentication: "none"}
	if name, required := modelCredentialName("anthropic", nil); name != "" || required {
		t.Fatalf("provider without a connection = %q %v", name, required)
	}
	if _, required := modelCredentialName("example", nil); required {
		t.Fatal("an unknown provider without connection has no key")
	}
	if _, required := modelCredentialName("ollama", local); required {
		t.Fatal("a connection without authentication has no key")
	}
	customName, _ := modelCredentialName("example", custom)
	if customName != custom.secretName("example") {
		t.Fatalf("connection key = %q", customName)
	}
	secrets := []struct {
		Name     string   `json:"name"`
		Stored   bool     `json:"stored"`
		Wrappers []string `json:"wrappers"`
	}{
		{Name: "anthropic", Stored: true, Wrappers: []string{"llm_core_rust"}},
		{Name: customName, Stored: false, Wrappers: []string{"llm_core_rust"}},
		{Name: custom.secretName("stored"), Stored: true, Wrappers: []string{"llm_core_rust"}},
		{Name: custom.secretName("ungranted"), Stored: true},
	}
	got := modelCredentialStatuses(map[string]*modelConnection{
		"anthropic": nil, "example": custom, "ollama": local, "stored": custom, "ungranted": custom,
	}, secrets, []string{"llm_core_rust"})
	want := map[string]string{"anthropic": "missing_connection", "stored": "stored", "ungranted": "unauthorized", "example": "missing", "ollama": "not_required"}
	for provider, state := range want {
		if got[provider].State != state {
			t.Errorf("%s = %q, want %q", provider, got[provider].State, state)
		}
	}
	if !policyInSync("Comparison with the active policy (g000001).\nNo difference.\n") ||
		policyInSync("Comparison with the active policy (g000001).\n+ secret anthropic: llm_core_rust\n") ||
		policyInSync("No generation installed: everything is new.\n") {
		t.Fatal("policyInSync misreads brique-sec diff")
	}
}
