/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package context

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

//brique:covers context.restart | In a deployed instance (prepared runtime)
func TestPreparedChildRestartRefusesChangedWrapperBeforeStopping(t *testing.T) {
	root := t.TempDir()
	writeChildContextFixture(t, root, "kid")
	raw := []byte("{\"format\":\"brique.deployment.wrappers\",\"version\":\"1\",\"platform\":\"linux/arm64\",\"files\":[],\"wrappers\":[]}")
	inventory, err := deployment.ReadPrepared(bytes.NewReader(raw), deployment.Digest(raw), "linux/arm64", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	registry := junction.NewContextCommRegistry()
	if err := registry.InstallPreparedWrappers(inventory); err != nil {
		t.Fatal(err)
	}
	parent := newContextLoopHarness(shared.ContextRunning)
	parent.dir = root
	parent.frame.CtxId = "/root"
	parent.frame.CtxCommReg = registry
	t.Cleanup(parent.Stop)
	if ok, reason := parent.controlOneChild(childOpStart, "kid"); !ok {
		t.Fatal(reason)
	}
	old := parent.childLoops["kid"]
	path := filepath.Join(root, "kid", "context.json")
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(content, &document); err != nil {
		t.Fatal(err)
	}
	engineConfig := document["brique"].(map[string]any)["engine_config"].(map[string]any)
	engineConfig["execution"].(map[string]any)["wrappers"] = []any{map[string]any{"wrapper_name": "new", "mode": "compiled"}}
	writeJSONFile(t, path, document)
	if ok, reason := parent.controlOneChild(childOpRestart, "kid"); ok || reason == "" {
		t.Fatalf("changed wrapper was not refused: %q", reason)
	}
	if parent.childLoops["kid"] != old || old.State() != shared.ContextRunning {
		t.Fatalf("the previous Context was stopped or replaced: %v", old.State())
	}
	delete(engineConfig["execution"].(map[string]any), "wrappers")
	writeJSONFile(t, path, document)
	capDir := filepath.Join(root, "kid", "capacity")
	if err := os.MkdirAll(capDir, 0755); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(capDir, "new.call.json"), map[string]any{
		"brique": map[string]any{"cap_name": "new.call", "kind": "compiled", "wrapper": "unavailable"},
	})
	if ok, reason := parent.controlOneChild(childOpRestart, "kid"); ok || reason == "" {
		t.Fatalf("unknown prepared binding was not refused: %q", reason)
	}
	if parent.childLoops["kid"] != old || old.State() != shared.ContextRunning {
		t.Fatalf("the previous Context was lost after a binding refusal: %v", old.State())
	}
}
