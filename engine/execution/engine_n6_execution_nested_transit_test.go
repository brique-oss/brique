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

package execution_test

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"brique_engine/engine/circulation"
)

const nestedTransitWrapper = `
import asyncio
import hashlib

from wrapper.runtime import WrapperRuntime


def build_bindings(runtime):
    async def probe(params):
        raw = params["data"]
        transport = "inline"
        if isinstance(raw, dict):
            transport = next((key for key in ("@object", "@file", "@matter") if key in raw), transport)
        data = await params.value("data")
        return {
            "transport": transport,
            "wrapper": runtime.wrapper_name,
            "digest": hashlib.sha256(data.encode()).hexdigest(),
        }

    async def send(params):
        result = await runtime.calls.call(
            to_context=params["context"],
            to_cap=params["capacity"],
            params={"data": "brique-transit-" * 8192},
        )
        return dict(result)

    # Both processes expose the same probe name at their own context boundary.
    capacities = {("", "transit.probe"): probe, ("", "transit.send"): send}
    if runtime.wrapper_name == "transit_parent":
        capacities[("nested", "transit.probe.parent")] = probe
    return {"capacities": capacities}


if __name__ == "__main__":
    asyncio.run(WrapperRuntime().run())
`

func TestEngine_N6_EXEC_NestedWrapperTransitUsesTheCapacityBinding(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skipf("python3 unavailable: %v", err)
	}
	_, file, _, _ := runtime.Caller(0)
	repo := filepath.Dir(filepath.Dir(filepath.Dir(file)))
	pythonLib := filepath.Join(repo, "templates", "instance", "wrapper", "python", "lib")

	rootDir := copyN6ExecutionSandboxRoot(t)
	patchN6ExecutionContextForRuntime(t, filepath.Join(rootDir, "context.json"), reserveLocalAddrExecution(t), true)
	parentDir := filepath.Join(rootDir, "workspace")
	childDir := filepath.Join(parentDir, "nested")
	configureNestedTransitWrapper(t, parentDir, pythonLib, "transit_parent", "nested")
	configureNestedTransitWrapper(t, childDir, pythonLib, "transit_child")
	writeNestedTransitCapacity(t, childDir, "transit.probe.parent", "transit_parent", "nested")

	h := startEngineN6ExecutionHarnessOnRootDir(t, rootDir)
	parent := n6ExecutionWorkspaceID
	child := parent + "/nested"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Repeat("brique-transit-", 8192))))
	for _, tc := range []struct {
		name, from, to, capacity, wrapper, transport string
	}{
		{"parent to child wrapper", parent, child, "transit.probe", "transit_child", "@file"},
		{"child to parent wrapper", child, parent, "transit.probe", "transit_parent", "@file"},
		{"child capacity served by parent", parent, child, "transit.probe.parent", "transit_parent", "@object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := callN6ExecutionUserCap(t, h, tc.from, "nested-transit-"+tc.capacity+"-"+tc.wrapper,
				"transit.send", map[string]any{"context": tc.to, "capacity": tc.capacity})
			if resp.Status != circulation.ValueStatusOK {
				t.Fatalf("transit.send status=%q error=%#v", resp.Status, resp.Error)
			}
			payload := mustExecutionPayloadMap(t, resp.Payload)
			if payload["wrapper"] != tc.wrapper || payload["transport"] != tc.transport || payload["digest"] != digest {
				t.Fatalf("receiver reported %#v, want wrapper %s, transport %s and digest %s",
					payload, tc.wrapper, tc.transport, digest)
			}
		})
	}
}

func configureNestedTransitWrapper(t *testing.T, dir, pythonLib, wrapper string, children ...string) {
	t.Helper()
	codeDir := filepath.Join(dir, "code", wrapper)
	if err := os.MkdirAll(codeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codeDir, "bindings.py"), []byte(nestedTransitWrapper), 0o644); err != nil {
		t.Fatal(err)
	}
	writeNestedTransitJSON(t, filepath.Join(dir, "context.json"), map[string]any{"brique": map[string]any{
		"ctx_name": filepath.Base(dir), "ctx_version": "1", "engine_version": "0.0.1",
		"children_list": children,
		"engine_config": map[string]any{
			"communication": map[string]any{
				"wrapper_boundary": []string{wrapper},
				"interfaces": []any{map[string]any{
					"name": wrapper, "type": "wrapper", "driver": "ws",
					"config": map[string]any{"path": "/wrapper/" + wrapper, "ingress_enabled": true, "egress_enabled": true},
				}},
			},
			"execution": map[string]any{"wrappers": []any{map[string]any{
				"wrapper_name": wrapper, "mode": "interpreted", "ready_timeout_ms": 5000,
				"run": map[string]any{
					"cmd": []string{"python3", "bindings.py"},
					"env": map[string]string{"PYTHONPATH": pythonLib, "PYTHONDONTWRITEBYTECODE": "1", "BRIQUE_WRAPPER_NAME": wrapper},
				},
			}}},
			"reflexive": map[string]any{},
			"trace":     map[string]any{"enabled": false},
		},
	}})
	writeNestedTransitCapacity(t, dir, "transit.probe", wrapper, "")
	writeNestedTransitCapacity(t, dir, "transit.send", wrapper, "")
}

func writeNestedTransitCapacity(t *testing.T, dir, name, wrapper, relative string) {
	t.Helper()
	capDir := filepath.Join(dir, "capacity")
	if err := os.MkdirAll(capDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeNestedTransitJSON(t, filepath.Join(capDir, name+".json"), map[string]any{
		"brique":    map[string]any{"cap_name": name, "kind": "interpreted", "wrapper": wrapper, "lang": "python", "rel_ctx": relative},
		"objective": map[string]any{"name": name},
	})
}

func writeNestedTransitJSON(t *testing.T, path string, value any) {
	t.Helper()
	content, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
}
