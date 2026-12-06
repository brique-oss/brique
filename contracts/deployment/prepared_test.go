/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deployment

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSealAndVerifyPreparedFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wrapper")
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0755); err != nil {
			t.Fatal(err)
		}
	}
	write("original")
	manifest := WrapperManifest{
		Format: WrapperFormat, Version: Version, Platform: "linux/arm64",
		Wrappers: []Wrapper{{
			Name: "w1", Context: "/root/service", Mode: "compiled",
			Command:  []string{WrapperImageRoot + "/wrapper"},
			Bindings: []Binding{{Context: "/root/service/child", Capacity: "example.call"}},
		}},
	}
	// A preparation plan omits generated fields.
	plan, err := json.Marshal(map[string]any{
		"format": manifest.Format, "version": manifest.Version, "platform": manifest.Platform,
		"wrappers": manifest.Wrappers,
	})
	if err != nil {
		t.Fatal(err)
	}
	definition := map[string]any{"wrapper_name": "w1", "mode": "compiled"}
	sealed, err := Seal(bytes.NewReader(plan), dir, func(context, wrapper string) (map[string]any, error) {
		if context != "/root/service" || wrapper != "w1" {
			t.Fatalf("unexpected wrapper %s/%s", context, wrapper)
		}
		return definition, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	read := func() (*Prepared, error) {
		return ReadPrepared(bytes.NewReader(sealed), Digest(sealed), manifest.Platform, dir)
	}
	prepared, err := read()
	if err != nil {
		t.Fatal(err)
	}
	digest, _ := DefinitionDigest(definition)
	command, err := prepared.Resolve("/root/service", "w1", "compiled", digest)
	if err != nil || len(command) != 1 || command[0] != path ||
		!prepared.AllowsBinding("w1", "compiled", "/root/service/child", "example.call") ||
		prepared.AllowsBinding("w1", "compiled", "/root/service", "example.call") ||
		!prepared.AllowsTransportBinding("w1", "/root/service", "@wrapper_w1:/child", "example.call") ||
		prepared.AllowsTransportBinding("w1", "/root/service", "@wrapper_w1:/root/service/child", "example.call") {
		t.Fatalf("invalid prepared result %v, %v", command, err)
	}
	write("modified")
	if _, err := read(); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
		t.Fatalf("expected file digest mismatch, got %v", err)
	}
	write("original")
	extra := filepath.Join(dir, "unlisted")
	if err := os.WriteFile(extra, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); err == nil || !strings.Contains(err.Error(), "unexpected prepared") {
		t.Fatalf("expected unlisted file refusal, got %v", err)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); err == nil || !strings.Contains(err.Error(), "missing prepared") {
		t.Fatalf("expected missing file refusal, got %v", err)
	}
}
