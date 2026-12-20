//go:build unix

/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A start that fails once engine.pid is taken releases it: the next start is not
// refused, or misled, by the file of an engine that never ran.
func TestAFailedStartReleasesEnginePID(t *testing.T) {
	binary := buildStopTestEngine(t)
	security, err := os.MkdirTemp("/tmp", "brique-sec-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(security) })
	if err := os.Chmod(security, 0o700); err != nil {
		t.Fatal(err)
	}
	runtimeDirectory, err := os.MkdirTemp("/tmp", "brique-run-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDirectory) })
	command := exec.Command(binary, "-root_path", stopTestRoot(t), "-security_dir", security,
		"-runtime_dir", runtimeDirectory, "-websocket_addr", "127.0.0.1:0")
	output, err := command.CombinedOutput()
	if err == nil || !strings.Contains(string(output), "security runtime failed to initialize") {
		t.Fatalf("the start did not fail in the security runtime: %v\n%s", err, output)
	}
	if _, err := os.Stat(filepath.Join(security, "engine.pid")); !os.IsNotExist(err) {
		t.Fatalf("engine.pid was left behind by the failed start: %v", err)
	}
}
