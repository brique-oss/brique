/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDeploymentUsesDeclaredPythonRequirements(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux builder shell fixture")
	}
	instance, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"root/context.json":          `{"brique":{"engine_config":{"execution":{"wrappers":[{"wrapper_name":"demo","mode":"interpreted","run":{"cmd":["python3","main.py"],"env_name":"demo"}}]}}}}`,
		"root/code/demo/main.py":     "pass\n",
		"envs/demo/environment.json": `{"prepare":{"type":"python-venv","requirements":"dependencies.txt"}}`,
		"envs/demo/dependencies.txt": "declared-dependency\n",
		"envs/demo/requirements.txt": "unused-dependency\n",
	} {
		file := filepath.Join(instance, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	// Stand in for pip so this experiment checks the selected input without using the network.
	if err := os.WriteFile(filepath.Join(bin, "python3"), []byte(`#!/bin/sh
set -eu
while [ "$#" -gt 0 ]; do
  case "$1" in
    --target) target=$2; shift;;
    -r) requirements=$2; shift;;
  esac
  shift
done
mkdir -p "$target"
cp "$requirements" "$target/installed.txt"
`), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, artifacts, err := PrepareDeploymentWrappersHere(t.Context(), filepath.Join(instance, "root"), "linux/arm64", t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	installed, err := os.ReadFile(filepath.Join(artifacts, "envs", "demo", "installed.txt"))
	if err != nil || string(installed) != "declared-dependency\n" {
		t.Fatalf("deployment did not use the declared dependency file: %q, %v", installed, err)
	}
}

// The template's definition is the one every new instance receives: it must be complete and pinned.
func TestTheTemplateDeploymentDefinitionIsPinnedAndComplete(t *testing.T) {
	images, err := readDeploymentImages(filepath.Join("..", "templates", "instance", "deploy"))
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range append(deploymentImageRoles, "web_proxy") {
		if !strings.Contains(images.Images[role], "@sha256:") {
			t.Errorf("image %s is not pinned by digest: %q", role, images.Images[role])
		}
	}
}

func TestDeploymentImagesRefuseAnUnpinnedOrIncompleteDefinition(t *testing.T) {
	write := func(t *testing.T, images string, files ...string) string {
		directory := t.TempDir()
		if err := os.WriteFile(filepath.Join(directory, "images.json"), []byte(images), 0o600); err != nil {
			t.Fatal(err)
		}
		for _, name := range files {
			if err := os.WriteFile(filepath.Join(directory, name), []byte("FROM scratch\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return directory
	}
	digest := "@sha256:" + strings.Repeat("a", 64)
	complete := `{"format":"brique.deployment.images","version":"1","images":{"base":"b` + digest + `","builder":"c` + digest + `","go":"g` + digest + `","rust":"r` + digest + `"}}`
	if _, err := readDeploymentImages(write(t, complete, "Dockerfile", "Dockerfile.builder")); err != nil {
		t.Fatalf("complete definition: %v", err)
	}
	for name, directory := range map[string]string{
		"tag instead of digest": write(t, strings.Replace(complete, "g"+digest, "golang:1.25", 1), "Dockerfile", "Dockerfile.builder"),
		"missing role":          write(t, strings.Replace(complete, `,"rust":"r`+digest+`"`, "", 1), "Dockerfile", "Dockerfile.builder"),
		"wrong format":          write(t, strings.Replace(complete, "brique.deployment.images", "other", 1), "Dockerfile", "Dockerfile.builder"),
		"no builder recipe":     write(t, complete, "Dockerfile"),
	} {
		if _, err := readDeploymentImages(directory); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestTheBuildContextCarriesTheRuntimeTheDefinitionAndTheEntrypoint(t *testing.T) {
	runtime, definition := t.TempDir(), t.TempDir()
	if err := os.MkdirAll(filepath.Join(runtime, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	for file, content := range map[string]string{
		filepath.Join(runtime, "bin", "brique-launcher"): "binary",
		filepath.Join(runtime, "brique-runtime.json"):    "{}",
		filepath.Join(definition, "Dockerfile"):          "FROM base",
		filepath.Join(definition, "images.json"):         "{}",
	} {
		if err := os.WriteFile(file, []byte(content), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	var archive bytes.Buffer
	if err := writeDeploymentBuildContext(&archive, runtime, definition); err != nil {
		t.Fatal(err)
	}
	names := map[string]int64{}
	reader := tar.NewReader(&archive)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names[header.Name] = header.Mode
		// Docker's builder compares size and time: a fixed time let a rebuilt file of the same size keep its old content.
		if header.ModTime.Unix() <= 0 {
			t.Errorf("%s has no modification time", header.Name)
		}
		if header.Name == "runtime/bin/brique-launcher" {
			info, err := os.Stat(filepath.Join(runtime, "bin", "brique-launcher"))
			// tar keeps whole seconds.
			if difference := header.ModTime.Sub(info.ModTime()); err != nil || difference > time.Second || difference < -time.Second {
				t.Errorf("runtime/bin/brique-launcher time = %v, want the file's %v", header.ModTime, info.ModTime())
			}
		}
	}
	for _, name := range []string{"runtime/bin/brique-launcher", "runtime/brique-runtime.json", "deploy/Dockerfile", "deploy/images.json", "deploy/prepared-entrypoint.sh", "build.sh"} {
		if _, ok := names[name]; !ok {
			t.Errorf("%s is missing from the build context: %v", name, names)
		}
	}
	if names["runtime/bin/brique-launcher"]&0o111 == 0 || names["deploy/prepared-entrypoint.sh"]&0o111 == 0 {
		t.Error("executables lost their execute bit")
	}
}

func TestTheDeployedRootListensBehindCaddyAndKeepsEverythingElse(t *testing.T) {
	existing := `{"brique":{"name":"root","engine_config":{"communication":{"interfaces":[
		{"name":"main","driver":"ws","type":"ui","config":{"path":"/ws"}},
		{"name":"outerCtx","driver":"https","type":"outerCtx","config":{"addr":"0.0.0.0:8443","path":"/brique","ingress_enabled":true,"egress_enabled":true}}]}}}}`
	for name, source := range map[string]string{
		"existing outerCtx": existing,
		"no outerCtx":       `{"brique":{"name":"root","engine_config":{"communication":{"interfaces":[{"name":"main","driver":"ws","type":"ui","config":{"path":"/ws"}}]}}}}`,
	} {
		raw, err := deployedRootDescriptor([]byte(source))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var descriptor struct {
			Brique struct {
				Name         string `json:"name"`
				EngineConfig struct {
					Communication struct {
						Interfaces []struct {
							Name, Driver string
							Config       map[string]any
						}
					}
				} `json:"engine_config"`
			}
		}
		if err := json.Unmarshal(raw, &descriptor); err != nil {
			t.Fatal(err)
		}
		interfaces := descriptor.Brique.EngineConfig.Communication.Interfaces
		if descriptor.Brique.Name != "root" || len(interfaces) != 2 || interfaces[0].Name != "main" {
			t.Fatalf("%s: other fields changed: %s", name, raw)
		}
		outer := interfaces[1]
		if outer.Name != "outerCtx" || outer.Driver != "https" || outer.Config["addr"] != "127.0.0.1:18443" || outer.Config["path"] != "/brique" {
			t.Fatalf("%s: outerCtx = %+v", name, outer)
		}
		// Caddy relays from 127.0.0.1 and names the client address for the per-address budget.
		if proxies, _ := outer.Config["trusted_proxy"].([]any); len(proxies) != 1 || proxies[0] != "127.0.0.1" {
			t.Fatalf("%s: trusted_proxy = %v", name, outer.Config["trusted_proxy"])
		}
	}
	if _, err := deployedRootDescriptor([]byte(`{"brique":{"engine_config":{"communication":{"interfaces":[{"name":"outerCtx","driver":"ws"}]}}}}`)); err == nil {
		t.Fatal("a non-HTTPS outerCtx was accepted")
	}
}

func TestTheDeploymentArchiveCarriesTheBuildInputsButNoBuildOutput(t *testing.T) {
	instance := t.TempDir()
	root := filepath.Join(instance, "root")
	for file, content := range map[string]string{
		"root/context.json":                         `{"brique":{"name":"root"}}`,
		"root/llm/context.json":                     `{"brique":{}}`,
		"root/llm/code/llm_core_rust/Cargo.toml":    "[package]",
		"root/llm/code/llm_core_rust/main.rs":       "fn main(){}",
		"root/llm/code/llm_core_rust/target/x/big":  "artifact",
		"envs/env1/requirements.txt":                "httpx",
		"envs/env1/environment.json":                pythonEnvironmentDescriptor,
		"envs/env1/venv/lib/site.py":                "venv",
		"wrapper/python/brique/__init__.py":         "",
		"wrapper/python/brique/__pycache__/a.pyc":   "cache",
		"wrapper/rust/lib/target/debug/libbrique.a": "artifact",
	} {
		full := filepath.Join(instance, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	if err := writeDeploymentArchive(writer, Instance{Alias: "probe", RootPath: root}, deployRequest{Alias: "probe", deploymentTarget: deploymentTarget{Directory: "/srv/probe"}}); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	names := map[string]bool{}
	reader := tar.NewReader(&archive)
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		names[header.Name] = true
	}
	for _, name := range []string{"instance/root/context.json", "instance/root/llm/code/llm_core_rust/main.rs", "instance/envs/env1/requirements.txt", "instance/envs/env1/environment.json", "instance/wrapper/python/brique/__init__.py"} {
		if !names[name] {
			t.Errorf("%s is missing", name)
		}
	}
	for name := range names {
		if strings.Contains(name, "/target/") || strings.Contains(name, "/venv/") || strings.Contains(name, "__pycache__") {
			t.Errorf("build output %s was archived", name)
		}
	}
}
