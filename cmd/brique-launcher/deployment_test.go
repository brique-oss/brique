/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"brique_engine/contracts/deployment"
)

func TestDeploymentValidateCLI(t *testing.T) {
	dir := t.TempDir()
	wrappers := []byte("{\"format\":\"brique.deployment.wrappers\",\"version\":\"1\",\"platform\":\"linux/amd64\",\"files\":[],\"wrappers\":[]}")
	wrapperPath := filepath.Join(dir, "wrappers.json")
	manifestPath := filepath.Join(dir, "deployment.json")
	if err := os.WriteFile(wrapperPath, wrappers, 0600); err != nil {
		t.Fatal(err)
	}
	m := deployment.Manifest{
		Format: deployment.Format, Version: deployment.Version, Alias: "demo",
		ExpectedPublicKeyFingerprint: "bk1_" + strings.Repeat("A", 43),
		Paths:                        deployment.Paths{Instance: "/srv/brique/demo/instance", Security: "/srv/brique/demo/machine"},
		Runtime: deployment.Runtime{
			Commit: strings.Repeat("a", 40), ImageDigest: deployment.Digest([]byte("image")),
			Platform: "linux/amd64", WrapperManifestDigest: deployment.Digest(wrappers),
		},
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, raw, 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"deployment", "validate", manifestPath, wrapperPath, "--json"}
	var out, stderr bytes.Buffer
	if code := run(context.Background(), args, &out, &stderr); code != 0 ||
		!strings.Contains(out.String(), "\"platform\": \"linux/amd64\"") {
		t.Fatalf("unexpected validation result %q, stderr %q, exit %d", out.String(), stderr.String(), code)
	}
	if err := os.WriteFile(wrapperPath, append(wrappers, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	stderr.Reset()
	if code := run(context.Background(), args, &out, &stderr); code != 1 ||
		!strings.Contains(stderr.String(), "wrapper manifest digest") || out.Len() != 0 {
		t.Fatalf("unexpected digest mismatch result %q, stderr %q, exit %d", out.String(), stderr.String(), code)
	}
}

func TestDeploymentSealAndVerifyCLI(t *testing.T) {
	dir := t.TempDir()
	root, artifacts := filepath.Join(dir, "root"), filepath.Join(dir, "artifacts")
	plan, manifest := filepath.Join(dir, "plan.json"), filepath.Join(dir, "wrappers.json")
	for _, directory := range []string{root, artifacts} {
		if err := os.Mkdir(directory, 0755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, contents string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(name, []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(artifacts, "wrapper"), "artifact bytes", 0755)
	write(filepath.Join(root, "context.json"), `{"brique":{"engine_config":{"execution":{"wrappers":[
		{"wrapper_name":"demo","mode":"compiled","run":{"cmd":["./demo"]}}
	]}}}}`, 0600)
	write(plan, `{"format":"brique.deployment.wrappers","version":"1","platform":"linux/arm64","wrappers":[
		{"context":"/root","name":"demo","mode":"compiled","command":["/opt/brique/wrappers/wrapper"],
		 "bindings":[{"context":"/root","capacity":"demo.call"}]}
	]}`, 0600)
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"deployment", "seal-wrappers", root, plan, artifacts}, &out, &stderr); code != 0 {
		t.Fatalf("seal returned %d: %s", code, stderr.String())
	}
	write(manifest, out.String(), 0600)
	digest := deployment.Digest(out.Bytes())
	out.Reset()
	if code := run(context.Background(), []string{"deployment", "verify-wrappers", manifest, digest, "linux/arm64", artifacts}, &out, &stderr); code != 0 {
		t.Fatalf("verify returned %d: %s", code, stderr.String())
	}
	if !strings.Contains(out.String(), "verified") {
		t.Fatal(out.String())
	}
}
