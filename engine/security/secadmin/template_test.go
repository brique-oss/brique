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

package secadmin

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"brique_engine/engine/security/hostdir"
	"brique_engine/engine/security/policysrc"
)

const templateSecurityDir = "../../../templates/instance/security"

// Test the policy shipped with the instance template using the same evaluator
// as brique-sec simulate, before an instance is provisioned.
func TestInstanceTemplateMCPPolicy(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(templateSecurityDir, "access.json"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := policysrc.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := policysrc.Validate(src); err != nil {
		t.Fatal(err)
	}

	type policyCase struct {
		principal, verb, target string
		allowed                 bool
	}
	cases := []policyCase{
		{"local.mcp_reader", "call", "/root/llm/capacity/infer", true},
		{"local.mcp_remote", "call", "/root/mcp/client/capacity/call", false},
		{"local.mcp_remote", "call", "/root/mcp/client/capacity/status", false},
		{"local.mcp_remote", "call", "/root/llm/capacity/infer", true},
		{"local.mcp_remote", "write", "/root/agentic/matter/x", false},
		{"local.mcp_reader", "call", "/root/mcp/capacity/brique.intention", true},
		{"local.ui", "call", "/root/agentic/runtime/capacity/pilot.activate", true},
		{"local.ui", "define", "/root/mcp/client/capacity/call", false},
		{"local.ui", "define", "/root/agentic/runtime/capacity/pilot.activate", true},
		{"local.ui", "control", "/root/mcp/client", false},
		{"local.ui", "control", "/root/agentic", true},
		{"local.ui", "write", "/root/mcp/client/matter/x", false},
		{"local.ui", "read", "/root/mcp/client/capacity/call", true},
		{"local.mcp_reader", "call", "/ROOT/MCP/Client/capacity/CALL", false},
		{"local.ui", "write", "/root/mcp/client/matter/Commande_CMD-1042", false},
	}
	for _, capacity := range []string{"call", "tools", "status"} {
		target := "/root/mcp/client/capacity/" + capacity
		cases = append(cases,
			policyCase{"local.mcp_reader", "call", target, false},
			policyCase{"local.ui", "call", target, false},
			policyCase{"local.agentic_core_python", "call", target, true},
			policyCase{"local.agentic_core_rust", "call", target, true},
		)
	}
	for _, principal := range []string{"local.agentic_core_python", "local.agentic_core_rust"} {
		cases = append(cases,
			policyCase{principal, "call", "/root/llm/capacity/infer", true},
			policyCase{principal, "call", "/root/agentic/mailbox/capacity/mailbox.send", true},
			policyCase{principal, "write", "/root/agentic/matter/x", true},
			policyCase{principal, "define", "/root/agentic/capacity/x", false},
			policyCase{principal, "write", "/root/agentic/matter/Commande_CMD-1042", true},
		)
	}
	for _, principal := range []string{"local.llm_core_rust", "local.llm_core_python"} {
		cases = append(cases,
			policyCase{principal, "read", "/root/llm/matter/model_configuration", true},
			policyCase{principal, "call", "/root/llm/capacity/infer", true},
			policyCase{principal, "call", "/root/mcp/client/capacity/call", false},
			policyCase{principal, "write", "/root/llm/matter/model_configuration", false},
		)
	}
	for _, tc := range cases {
		t.Run(tc.principal+"/"+tc.verb+tc.target, func(t *testing.T) {
			decision, err := SimulateSourceAs(src, tc.principal, "", tc.verb, tc.target)
			if err != nil {
				t.Fatal(err)
			}
			if decision.Allowed != tc.allowed {
				t.Errorf("decision = %+v, want allowed=%v", decision, tc.allowed)
			}
		})
	}
}

// The template carries local profiles under a reserved name. Init names the
// instance and signs those rights with its own keys.
func TestTheInstanceTemplateInitializesWithItsLocalPolicy(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(templateSecurityDir, "access.json"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := policysrc.Decode(raw)
	if err != nil {
		t.Fatalf("the template's access source is not valid: %v", err)
	}
	if err := policysrc.Validate(src); err != nil {
		t.Fatal(err)
	}
	if src.InstanceID != hostdir.TemplateInstanceID || len(src.Peers) != 0 || len(src.Secrets) != 0 {
		t.Fatalf("the template source is %+v", src)
	}
	for _, name := range []string{"local.ui", "local.mcp_reader", "local.mcp_remote", "local.agentic_core_rust", "local.agentic_core_python", "local.llm_core_rust", "local.llm_core_python"} {
		if principal := src.Principals[name]; principal == nil || principal.Kind != "local" || len(principal.Grants) == 0 {
			t.Fatalf("template is missing local policy for %s", name)
		}
	}
	// The Python and Rust cores are interchangeable: a capacity moved from one to the other keeps the same doors.
	for python, rust := range map[string]string{"local.agentic_core_python": "local.agentic_core_rust", "local.llm_core_python": "local.llm_core_rust"} {
		if !reflect.DeepEqual(src.Principals[python], src.Principals[rust]) {
			t.Fatalf("%s and %s have different policies", python, rust)
		}
	}

	// An instance made from it: <instance>/root next to <instance>/security.
	instance := t.TempDir()
	root := filepath.Join(instance, "root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(instance, "security"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instance, "security", "access.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("APPDATA", os.Getenv("HOME"))
	t.Setenv(hostdir.Environment, "")
	if locations, err := hostdir.Resolve(root, ""); err != nil || locations.Machine != "" {
		t.Fatalf("an instance that was never named configured security: %+v, %v", locations, err)
	}

	d := &Dir{Root: filepath.Join(t.TempDir(), "machine"), PolicyRoot: filepath.Join(instance, "security"),
		Now: func() time.Time { return time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC) }}
	if _, err := d.Init(InitOptions{}); err == nil {
		t.Fatal("init ran without a name for an instance that still has the template's")
	}
	if _, err := d.Init(InitOptions{InstanceID: hostdir.TemplateInstanceID}); err == nil {
		t.Fatal("init accepted the reserved name")
	}
	if _, err := d.Init(InitOptions{InstanceID: "monsite"}); err != nil {
		t.Fatalf("naming the instance: %v", err)
	}
	renamed, err := d.LoadSource()
	if err != nil || renamed.InstanceID != "monsite" || len(renamed.Principals) != len(src.Principals) {
		t.Fatalf("the source after init = %+v, %v", renamed, err)
	}
	if generation, err := d.LoadGeneration("g000001"); err != nil || len(generation.Policy.Principals) != len(src.Principals) {
		t.Fatalf("the first signed policy does not include the local profiles: %+v, %v", generation, err)
	}
	if id, err := hostdir.InstanceID(root); err != nil || id != "monsite" {
		t.Fatalf("the instance is named %q, %v", id, err)
	}
	// An existing external identity under the reserved name still requires an explicit rename.
	filled, _ := policysrc.Decode(raw)
	public, _ := newPublicKey(t)
	filled.Principals = map[string]*policysrc.Principal{"alice": {Kind: "instance", Keys: []policysrc.Key{{PublicKey: public}}}}
	other := &Dir{Root: filepath.Join(t.TempDir(), "machine"), PolicyRoot: filepath.Join(t.TempDir(), "security"), Now: d.Now}
	if err := other.SaveSource(filled); err != nil {
		t.Fatal(err)
	}
	if _, err := other.Init(InitOptions{InstanceID: "monsite"}); err == nil {
		t.Fatal("a source with an external identity was renamed")
	}
}
