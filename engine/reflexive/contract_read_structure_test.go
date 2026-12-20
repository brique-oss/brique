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

package reflexive

// Contract tests of read.structure (engine/reflexive/capacity/read.structure.json).

import (
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
)

func structureContract(t *testing.T) *reflexiveContract {
	c := newReflexiveContract(t)
	c.put("context.json", `{"brique":{"ctx_name":"root","children_list":["kid"]}}`)
	c.put("kid/context.json", `{"brique":{"ctx_name":"kid","children_list":["grand"]}}`)
	c.put("kid/capacity/k.json", `{}`)
	c.put("kid/grand/context.json", `{"brique":{"ctx_name":"grand","children_list":[]}}`)
	c.put("kid/grand/capacity/g.json", `{}`)
	c.put("capacity/b.json", `{}`)
	c.put("capacity/a.json", `{}`)
	c.put("document/d.json", `{}`)
	c.put("schema/s.json", `{}`)
	c.put("code/lib/x.js", "x")
	c.put("ui/view.html", "<p>")
	c.put("matter/m1.matter.json", `{}`)
	for _, excluded := range []string{"build/out.txt", "tmp/t", "trace/t.log", "misc/z.txt"} {
		c.put(excluded, "x")
	}
	return c
}

type structureNode map[string]any

func (n structureNode) children() []structureNode {
	raw, _ := n["children"].([]any)
	out := make([]structureNode, 0, len(raw))
	for _, child := range raw {
		m, _ := child.(map[string]any)
		out = append(out, structureNode(m))
	}
	return out
}

// walk returns every node by path.
func (n structureNode) walk(out map[string]structureNode) map[string]structureNode {
	if out == nil {
		out = map[string]structureNode{}
	}
	path, _ := n["path"].(string)
	out[path] = n
	for _, child := range n.children() {
		child.walk(out)
	}
	return out
}

func readStructure(c *reflexiveContract, params map[string]any) (map[string]any, map[string]structureNode) {
	c.t.Helper()
	out := c.ok(c.call("read.structure", params))
	root, _ := out[circulation.KeyRoot].(map[string]any)
	return out, structureNode(root).walk(nil)
}

//brique:covers read.structure | The current context filesystem is the authoritative source for traversal results.
//brique:covers read.structure | depth greater than zero includes context contents
//brique:covers read.structure | Directory container nodes (capacity/, matter/, structure/, document/, schema/, code/, ui/) always have kind='dir'.
//brique:covers read.structure | matter and structure directory nodes are only included when their directory physically exists on disk.
//brique:covers read.structure | code/ and ui/ directories are scanned recursively
//brique:covers read.structure | build/, tmp/, trace/ and other non-Brique directories are excluded from traversal.
//brique:covers read.structure | On success, read.structure returns a root navigation node plus the effective normalized query parameters.
//brique:covers read.structure | Successful traversal returns deterministic sibling ordering
func TestReadStructureContractListsTheBriqueTree(t *testing.T) {
	c := structureContract(t)
	before := c.snapshot()
	out, nodes := readStructure(c, map[string]any{"depth": 1})
	params, _ := out[circulation.KeyParams].(map[string]any)
	if params["depth"] != float64(1) || params["max_per_path"] != float64(50) || nodes[""]["kind"] != "context" {
		t.Fatalf("root or params: %v", out)
	}
	want := map[string]string{"capacity": "dir", "capacity/a.json": "capacity", "document": "dir", "document/d.json": "document",
		"schema": "dir", "schema/s.json": "schema", "code": "dir", "code/lib": "dir", "code/lib/x.js": "file", "ui": "dir",
		"ui/view.html": "file", "matter": "dir", "matter/m1": "matter_item", "kid": "context", "kid/capacity/k.json": "capacity"}
	for path, kind := range want {
		if nodes[path] == nil || nodes[path]["kind"] != kind {
			t.Errorf("%s: %v, want kind %s", path, nodes[path], kind)
		}
	}
	for _, path := range []string{"build", "tmp", "trace", "misc", "structure", "kid/grand/capacity/g.json"} {
		if nodes[path] != nil {
			t.Errorf("%s is listed: %v", path, nodes[path])
		}
	}
	if names := nodes["capacity"].children(); len(names) != 2 || names[0]["name"] != "a.json" || names[1]["name"] != "b.json" {
		t.Fatalf("sibling order: %v", names)
	}
	// The listing follows the disk: a structure directory appears once it exists.
	if err := os.MkdirAll(filepath.Join(c.root, "structure"), 0o755); err != nil {
		t.Fatal(err)
	}
	c.put("structure/s1.json", `{}`)
	if _, again := readStructure(c, map[string]any{"depth": 1}); again["structure"] == nil || again["structure"]["kind"] != "dir" {
		t.Fatalf("structure directory: %v", again["structure"])
	}
	_ = before
}

//brique:covers read.structure | depth is normalized to a non-negative value and max_per_path is clamped
//brique:covers read.structure | depth zero returns only context nodes and recursively traverses the complete descendant context hierarchy.
//brique:covers read.structure | With depth zero, every returned node has kind context and no context content nodes are returned.
//brique:covers read.structure | When scope is provided, it must resolve to a local child context under the current context root.
func TestReadStructureContractDepthZeroAndScope(t *testing.T) {
	c := structureContract(t)
	out, nodes := readStructure(c, map[string]any{"depth": -3, "max_per_path": 0})
	if params := out[circulation.KeyParams].(map[string]any); params["depth"] != float64(0) || params["max_per_path"] != float64(50) {
		t.Fatalf("normalized params: %v", params)
	}
	for path, node := range nodes {
		if node["kind"] != "context" {
			t.Errorf("depth 0 returns %s of kind %v", path, node["kind"])
		}
	}
	if nodes["kid/grand"] == nil {
		t.Fatal("depth 0 does not reach the whole hierarchy")
	}
	_, scoped := readStructure(c, map[string]any{"scope": "kid", "depth": 1})
	if scoped["kid"] == nil || scoped["kid"]["kind"] != "context" || scoped["capacity/a.json"] != nil || scoped["kid/capacity/k.json"] == nil {
		t.Fatalf("scoped listing: %v", scoped)
	}
}

//brique:covers read.structure | Successful traversal returns deterministic sibling ordering
func TestReadStructureContractTruncatesPerPath(t *testing.T) {
	c := structureContract(t)
	_, nodes := readStructure(c, map[string]any{"depth": 1, "max_per_path": 1})
	capacity := nodes["capacity"]
	if capacity == nil {
		root := nodes[""]
		if root["children_truncated"] != true {
			t.Fatalf("root not marked truncated: %v", root)
		}
		return
	}
	if capacity["children_truncated"] != true || capacity["children_total"] != float64(2) || len(capacity.children()) != 1 {
		t.Fatalf("truncation metadata: %v", capacity)
	}
}

//brique:covers read.structure | code invalid, reason "invalid params" (details.field format)
//brique:covers read.structure | code not_found, reason scope_not_found
func TestReadStructureContractRefusesBadQueries(t *testing.T) {
	c := structureContract(t)
	c.fails(c.call("read.structure", map[string]any{"format": "tiny"}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidParams)
	// A depth or a limit that is not a number is ignored: the default applies.
	if params := c.ok(c.call("read.structure", map[string]any{"depth": "deep", "max_per_path": "many"}))[circulation.KeyParams].(map[string]any); params["depth"] != float64(1) || params["max_per_path"] != float64(50) {
		t.Fatalf("non-numeric limits: %v", params)
	}
	c.fails(c.call("read.structure", map[string]any{"scope": "../outside"}), circulation.ValueCodeInvalid, "invalid_scope")
	c.fails(c.call("read.structure", map[string]any{"scope": "ghost"}), circulation.ValueCodeNotFound, "scope_not_found")
	c.fails(c.call("read.structure", map[string]any{"scope": "capacity"}), circulation.ValueCodeNotFound, "scope_not_a_context")
}

//brique:covers read.structure | A directory that cannot be listed during traversal is left out of the result
func TestReadStructureContractSkipsAnUnlistableDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	c := structureContract(t)
	locked := filepath.Join(c.root, "document")
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	_, nodes := readStructure(c, map[string]any{"depth": 1})
	if nodes["document/d.json"] != nil || nodes["capacity/a.json"] == nil {
		t.Fatalf("unlistable directory: %v", nodes["document"])
	}
}
