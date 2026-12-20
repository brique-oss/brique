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

// Contract tests of edit.create, edit.delete, edit.duplicate, edit.patch_meaning and
// edit.get_element_template (engine/reflexive/capacity/edit.*.json).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
)

// editContract is a Context /root whose projection notifications are recorded.
type editContract struct {
	*reflexiveContract
	mu    sync.Mutex
	calls int
	hints []junction.ProjectionHint
}

func newEditContract(t *testing.T) *editContract {
	c := &editContract{reflexiveContract: newReflexiveContract(t)}
	registry := junction.NewContextCommRegistry()
	registry.SetProjectionNotifier(func(hints ...junction.ProjectionHint) {
		c.mu.Lock()
		c.calls++
		c.hints = append(c.hints, hints...)
		c.mu.Unlock()
	})
	c.loop.frame.CtxCommReg = registry // set before the first call reads the frame
	return c
}

// notified returns, and forgets, the notifications so far: their number and the
// element hints they named (a batch touching a Context asks for a full pass, with no hint).
func (c *editContract) notified() (int, []junction.ProjectionHint) {
	c.mu.Lock()
	defer c.mu.Unlock()
	calls, hints := c.calls, c.hints
	c.calls, c.hints = 0, nil
	return calls, hints
}

func (c *editContract) exists(rel string) bool {
	_, err := os.Stat(filepath.Join(c.root, filepath.FromSlash(rel)))
	return err == nil
}

func (c *editContract) children(rel string) []any {
	c.t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(c.read(rel)), &doc); err != nil {
		c.t.Fatal(err)
	}
	brique, _ := doc["brique"].(map[string]any)
	list, _ := brique["children_list"].([]any)
	return list
}

// batch runs an edit capacity on items and returns its result entries.
func (c *editContract) batch(capacity string, items ...any) []map[string]any {
	c.t.Helper()
	return c.items(c.ok(c.call(capacity, map[string]any{circulation.KeyItems: items})))
}

func item(fields ...any) map[string]any {
	out := map[string]any{}
	for index := 0; index+1 < len(fields); index += 2 {
		out[fields[index].(string)] = fields[index+1]
	}
	return out
}

func expectItemErrors(t *testing.T, results []map[string]any, want [][2]string) {
	t.Helper()
	if len(results) != len(want) {
		t.Fatalf("%d entries, want %d: %v", len(results), len(want), results)
	}
	for index, expected := range want {
		code, reason := itemError(results[index])
		if expected[0] == "ok" {
			if results[index]["ok"] != true {
				t.Errorf("entry %d failed: %v", index, results[index])
			}
			continue
		}
		if results[index]["ok"] != false || code != expected[0] || reason != expected[1] {
			t.Errorf("entry %d: %s/%s, want %s/%s (%v)", index, code, reason, expected[0], expected[1], results[index])
		}
	}
}

//brique:covers edit.create | Once params.items is valid the response is ok and result holds one entry per object item
//brique:covers edit.create | Supported types are context, capacity, schema and document.
//brique:covers edit.create | Every successful item notifies the Context's projection
//brique:covers edit.create | Context creation materializes the child context directory tree
//brique:covers edit.create | Non-context creation writes a meaning descriptor from either provided content or the embedded template
//brique:covers edit.create | resource_profile (light, standard or intensive) applies only to context creation
//brique:covers edit.create | On success, each result item reports ok=true with the normalized type and name of the created element.
//brique:covers edit.create | Document creation can also create an empty local content file
//brique:covers edit.create | A new context name (created, or the target_name of a context duplicate) must start with a lowercase letter
func TestEditCreateContract(t *testing.T) {
	c := newEditContract(t)
	results := c.batch("edit.create",
		item("type", "capacity", "name", "do_it"),
		item("type", "context", "name", "kid", "resource_profile", "light"),
		item("type", "document", "name", "guide", "content", map[string]any{"brique": map[string]any{"kind": "document", "file": "guide.md"}}),
		"skipped",
		item("type", "matter", "name", "m"),
		item("type", "widget", "name", "w"),
		item("type", "capacity", "name", "x", "resource_profile", "light"),
		item("type", "context", "name", "9kid"),
		item("type", "context", "name", "kid"),
		item("type", "capacity", "name", ""),
	)
	expectItemErrors(t, results, [][2]string{{"ok"}, {"ok"}, {"ok"},
		{"refused", "unsupported_type"}, {"invalid", "unsupported_type"}, {"invalid", "invalid_resource_profile"},
		{"invalid", "invalid_name"}, {"conflict", "exists"}, {"invalid", "missing_name"}})
	if results[0]["type"] != "capacity" || results[0]["name"] != "do_it" || !c.exists("capacity/do_it.json") {
		t.Fatalf("capacity: %v", results[0])
	}
	if !c.exists("kid/context.json") || !c.exists("kid/capacity") || len(c.children("context.json")) != 1 {
		t.Fatalf("context tree or parent list: %v", c.children("context.json"))
	}
	if !c.exists("document/guide.json") || c.read("document/guide.md") != "" {
		t.Fatal("document descriptor or empty content file missing")
	}
	if calls, _ := c.notified(); calls != 1 {
		t.Fatalf("%d notifications for one batch", calls)
	}
	c.batch("edit.create", item("type", "schema", "name", "shape"), item("type", "capacity", "name", "do_it"))
	if calls, hints := c.notified(); calls != 1 || len(hints) != 1 || hints[0].Name != "shape" || hints[0].ElementType != "schema" {
		t.Fatalf("element batch: %d calls, hints %v", calls, hints)
	}
	c.batch("edit.create", item("type", "capacity", "name", "do_it"))
	if calls, _ := c.notified(); calls != 0 {
		t.Fatal("a batch without success notified")
	}
}

//brique:covers edit.create | Embedded template order is preserved, and content_json is authoritative
func TestEditCreateContractKeepsTheCallerKeyOrder(t *testing.T) {
	c := newEditContract(t)
	c.batch("edit.create", item("type", "capacity", "name", "ordered",
		"content_json", `{"subjective":{},"objective":{"name":"ordered","description":"d"},"brique":{"cap_name":"ordered","kind":"dsl"},"functional":{"#root":{"role":"r"}}}`))
	text := c.read("capacity/ordered.json")
	if !(strings.Index(text, `"subjective"`) < strings.Index(text, `"objective"`) && strings.Index(text, `"objective"`) < strings.Index(text, `"brique"`)) {
		t.Fatalf("caller order lost:\n%s", text)
	}
}

//brique:covers edit.create | code invalid, reason "missing params"
//brique:covers edit.create | code invalid, reason "invalid params"
//brique:covers edit.delete | code invalid, reason "missing params"
//brique:covers edit.delete | code invalid, reason "invalid params"
//brique:covers edit.duplicate | code invalid, reason "missing params"
//brique:covers edit.duplicate | code invalid, reason "invalid params"
//brique:covers edit.patch_meaning | code invalid, reason "missing params"
//brique:covers edit.patch_meaning | code invalid, reason "invalid params"
func TestEditContractBatchesNeedItems(t *testing.T) {
	c := newEditContract(t)
	for _, capacity := range []string{"edit.create", "edit.delete", "edit.duplicate", "edit.patch_meaning"} {
		c.fails(c.call(capacity, nil), circulation.ValueCodeInvalid, circulation.ValueReasonMissingParams)
		c.fails(c.call(capacity, map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidParams)
		c.fails(c.call(capacity, map[string]any{circulation.KeyItems: "x"}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidParams)
		c.fails(c.call(capacity, map[string]any{circulation.KeyItems: []any{}}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidParams)
	}
}

//brique:covers edit.create | Item errors: missing_name, invalid_name, invalid_resource_profile
func TestEditCreateContractItemErrors(t *testing.T) {
	c := newEditContract(t)
	c.put("document/taken.md", "already here")
	results := c.batch("edit.create",
		item("type", "capacity", "name", "raw", "content_json", `[1]`),
		item("type", "document", "name", "escape", "content", map[string]any{"brique": map[string]any{"kind": "document", "file": "../../x"}}),
		item("type", "document", "name", "taken", "content", map[string]any{"brique": map[string]any{"kind": "document", "file": "taken.md"}}),
		item("type", "capacity", "name", "a/b"),
		item("type", "context", "name", "a/b"),
		item("type", "context", "name", ""),
	)
	expectItemErrors(t, results, [][2]string{{"invalid", "invalid_payload"}, {"invalid", "invalid_doc_path"}, {"conflict", "doc_exists"},
		{"invalid", "resolve_failed"}, {"invalid", "invalid_name"}, {"invalid", "missing_name"}})
	if c.read("document/taken.md") != "already here" || c.exists("document/taken.json") {
		t.Fatal("a refused document touched the disk")
	}
	if os.Geteuid() == 0 {
		return
	}
	// Engine-side failures are reported in the item, with nothing half written.
	c.batch("edit.create", item("type", "capacity", "name", "first"))
	if err := os.Chmod(filepath.Join(c.root, "capacity"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(c.root, "capacity"), 0o755) })
	c.put("context.json", "{broken")
	expectItemErrors(t, c.batch("edit.create", item("type", "capacity", "name", "second"), item("type", "context", "name", "kid")),
		[][2]string{{"internal", "write_failed"}, {"internal", "parent_update_failed"}})
	if err := os.Chmod(c.root, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(c.root, 0o755) })
	expectItemErrors(t, c.batch("edit.create", item("type", "context", "name", "other")), [][2]string{{"internal", "mkdir_failed"}})
}

//brique:covers edit.delete | Once params.items is valid the response is ok and result holds one entry per object item
//brique:covers edit.delete | Supported types are context, capacity, schema and document.
//brique:covers edit.delete | Every successful item notifies the Context's projection
//brique:covers edit.delete | Context deletion removes a whole child context tree and updates the parent child list.
//brique:covers edit.delete | Document deletion removes the meaning descriptor and best-effort removes the local content file
//brique:covers edit.delete | On success, each result item reports ok=true with the normalized type and name of the deleted element.
//brique:covers edit.delete | Mixed batches can succeed partially
//brique:covers edit.delete | Item errors: missing_name, invalid_doc_path, resolve_failed (invalid); scope_violation (refused); not_found
func TestEditDeleteContract(t *testing.T) {
	c := newEditContract(t)
	c.batch("edit.create", item("type", "capacity", "name", "gone"), item("type", "context", "name", "kid"),
		item("type", "document", "name", "guide", "content", map[string]any{"brique": map[string]any{"kind": "document", "file": "guide.md"}}))
	c.put("kid/capacity/deep.json", `{}`)
	c.put("document/bad.json", `{"brique":{"kind":"document","file":"../../x"}}`)
	c.notified()
	results := c.batch("edit.delete",
		item("type", "capacity", "name", "gone"), item("type", "context", "name", "kid"), item("type", "document", "name", "guide"),
		"skipped", item("type", "structure", "name", "s"), item("type", "widget", "name", "w"), item("type", "capacity", "name", "ghost"),
		item("type", "context", "name", "ghost"), item("type", "context", "name", ""), item("type", "capacity", "name", "a/b"),
		item("type", "document", "name", "bad"))
	expectItemErrors(t, results, [][2]string{{"ok"}, {"ok"}, {"ok"}, {"refused", "unsupported_type"}, {"invalid", "unsupported_type"},
		{"ok"}, {"not_found", "not_found"}, {"invalid", "missing_name"}, {"invalid", "resolve_failed"}, {"invalid", "invalid_doc_path"}})
	if results[0]["type"] != "capacity" || results[0]["name"] != "gone" || c.exists("capacity/gone.json") {
		t.Fatalf("capacity: %v", results[0])
	}
	if c.exists("kid") || len(c.children("context.json")) != 0 {
		t.Fatal("the child tree or its parent entry survived")
	}
	if c.exists("document/guide.json") || c.exists("document/guide.md") {
		t.Fatal("the document or its content survived")
	}
	if calls, _ := c.notified(); calls != 1 {
		t.Fatalf("%d notifications", calls)
	}
	// A child left outside the parent list (after parent_update_failed) is still deletable.
	c.put("orphan/context.json", `{"brique":{"ctx_name":"orphan","children_list":[]}}`)
	expectItemErrors(t, c.batch("edit.delete", item("type", "context", "name", "orphan")), [][2]string{{"ok"}})
	if c.exists("orphan") {
		t.Fatal("orphan child left")
	}
}

//brique:covers edit.delete | Item errors: missing_name, invalid_doc_path, resolve_failed (invalid); scope_violation (refused); not_found (a child Context
func TestEditDeleteContractEngineFailures(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	c := newEditContract(t)
	c.batch("edit.create", item("type", "capacity", "name", "held"), item("type", "context", "name", "kid"))
	if err := os.Chmod(filepath.Join(c.root, "capacity"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(c.root, "capacity"), 0o755) })
	c.put("context.json", "{broken")
	expectItemErrors(t, c.batch("edit.delete", item("type", "capacity", "name", "held"), item("type", "context", "name", "kid")),
		[][2]string{{"internal", "delete_failed"}, {"internal", "parent_update_failed"}})
}

func dup(kind, source, target string, more ...any) map[string]any {
	return item(append([]any{"type", kind, "source_name", source, "target_name", target}, more...)...)
}

//brique:covers edit.duplicate | Once params.items is valid the response is ok and result holds one entry per object item
//brique:covers edit.duplicate | Supported types are context, capacity, schema and document.
//brique:covers edit.duplicate | Every successful item notifies the Context's projection
//brique:covers edit.duplicate | Duplication is a pure copy primitive in v1 and refuses any patch payload in the same item.
//brique:covers edit.duplicate | Context duplication copies the whole child context tree while filtering out .git paths.
//brique:covers edit.duplicate | Descriptor duplication preserves source key order
//brique:covers edit.duplicate | When duplicating within the same context
//brique:covers edit.duplicate | When duplicating to a different context
//brique:covers edit.duplicate | On success, each result item reports ok=true with the normalized type plus source_name and target_name.
//brique:covers edit.duplicate | Document duplication preserves local content semantics
//brique:covers edit.duplicate | A new context name (created, or the target_name of a context duplicate) must start with a lowercase letter
func TestEditDuplicateContract(t *testing.T) {
	c := newEditContract(t)
	c.put("capacity/src.json", `{"subjective":{},"brique":{"cap_name":"src","kind":"dsl"},"objective":{"name":"src","description":"d"},"functional":{"#root":{"role":"r"}}}`)
	c.put("document/guide.json", `{"objective":{"title":"t"},"brique":{"kind":"document","file":"document/guide.md"}}`)
	c.put("document/guide.md", "content")
	c.batch("edit.create", item("type", "context", "name", "kid"))
	c.put("kid/.git/HEAD", "ref")
	c.put("kid/capacity/inner.json", `{}`)
	c.notified()
	results := c.batch("edit.duplicate",
		dup("capacity", "src", "copy"), dup("document", "guide", "guide2"), dup("context", "kid", "twin"),
		dup("capacity", "src", "src", "destination_ctx_id", "/root/kid"),
		"skipped", dup("structure", "s", "t"), dup("widget", "a", "b"), dup("capacity", "src", "patched", "patch", map[string]any{"objective": map[string]any{}}),
		dup("capacity", "src", "src"), dup("context", "kid", "9twin"))
	expectItemErrors(t, results, [][2]string{{"ok"}, {"ok"}, {"ok"}, {"ok"}, {"refused", "unsupported_item_type"}, {"invalid", "unsupported_item_type"},
		{"invalid", "patch_not_supported"}, {"invalid", "same_name"}, {"invalid", "invalid_name"}})
	if results[0]["source_name"] != "src" || results[0]["target_name"] != "copy" || results[0]["type"] != "capacity" {
		t.Fatalf("entry: %v", results[0])
	}
	if results[3]["destination_ctx_id"] != "/root/kid" || !c.exists("kid/capacity/src.json") {
		t.Fatalf("cross-context duplicate: %v", results[3])
	}
	copied := c.read("capacity/copy.json")
	if !(strings.Index(copied, `"subjective"`) < strings.Index(copied, `"brique"`) && strings.Index(copied, `"brique"`) < strings.Index(copied, `"objective"`)) {
		t.Fatalf("source order lost:\n%s", copied)
	}
	if c.read("document/guide2.md") != "content" || !strings.Contains(c.read("document/guide2.json"), `"document/guide2.md"`) {
		t.Fatalf("document copy:\n%s", c.read("document/guide2.json"))
	}
	if !c.exists("twin/capacity/inner.json") || c.exists("twin/.git") || len(c.children("context.json")) != 2 {
		t.Fatal("context copy, .git filter or parent list")
	}
	if calls, _ := c.notified(); calls != 1 {
		t.Fatalf("%d notifications", calls)
	}
}

//brique:covers edit.duplicate | Item errors: missing_name, invalid_name, same_name, patch_not_supported
func TestEditDuplicateContractItemErrors(t *testing.T) {
	c := newEditContract(t)
	c.put("capacity/src.json", `{"brique":{"cap_name":"src"}}`)
	c.put("capacity/taken.json", `{}`)
	c.put("capacity/broken.json", `[1]`)
	c.put("document/noext.json", `{"brique":{"kind":"document","file":"document/noext"}}`)
	c.put("document/noext", "x")
	c.put("document/escape.json", `{"brique":{"kind":"document","file":"../../x"}}`)
	c.put("document/clash.json", `{"brique":{"kind":"document","file":"document/clash.md"}}`)
	c.put("document/clash.md", "x")
	c.put("document/clash2.md", "already there")
	results := c.batch("edit.duplicate",
		dup("capacity", "", "x"), dup("capacity", "ghost", "x"), dup("capacity", "src", "taken"), dup("capacity", "broken", "x2"),
		dup("document", "noext", "y"), dup("document", "escape", "z"), dup("document", "clash", "clash2"),
		dup("capacity", "src", "x3", "destination_ctx_id", "/root/nowhere"), dup("context", "ghost", "twin"), dup("capacity", "a/b", "x4"))
	expectItemErrors(t, results, [][2]string{{"invalid", "missing_name"}, {"not_found", "source_read_failed"}, {"conflict", "exists"},
		{"invalid", "invalid_json"}, {"invalid", "missing_extension"}, {"invalid", "invalid_doc_path"}, {"conflict", "doc_exists"},
		{"not_found", "destination_not_found"}, {"not_found", "source_not_found"}, {"invalid", "resolve_failed"}})
	if c.read("document/clash2.md") != "already there" {
		t.Fatal("a refused duplicate overwrote a file")
	}
	if os.Geteuid() == 0 {
		return
	}
	if err := os.Chmod(filepath.Join(c.root, "capacity"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(c.root, "capacity"), 0o755) })
	expectItemErrors(t, c.batch("edit.duplicate", dup("capacity", "src", "copy")), [][2]string{{"internal", "write_failed"}})
}

func patchItem(kind, name string, more ...any) map[string]any {
	return item(append([]any{"type", kind, "name", name}, more...)...)
}

//brique:covers edit.patch_meaning | Once params.items is valid the response is ok and result holds one entry per object item
//brique:covers edit.patch_meaning | Supported types are context, capacity, schema and document.
//brique:covers edit.patch_meaning | Every successful item notifies the Context's projection
//brique:covers edit.patch_meaning | Each successful item replaces only the provided top-level sections
//brique:covers edit.patch_meaning | semantic_patch supports ordered set, add, remove, delete, insert, and test operations
//brique:covers edit.patch_meaning | Existing descriptor keys retain their source order
//brique:covers edit.patch_meaning | patch_json is authoritative when supplied
//brique:covers edit.patch_meaning | On success, each result item reports ok=true with the normalized type and name of the patched element.
//brique:covers edit.patch_meaning | Mixed batches can succeed partially
func TestEditPatchMeaningContract(t *testing.T) {
	c := newEditContract(t)
	c.put("capacity/cap.json", `{"subjective":{"tone":"old"},"brique":{"cap_name":"cap","kind":"dsl"},"objective":{"name":"cap","tags":["a","c"],"old":1}}`)
	c.put("schema/sch.json", `{"brique":{"kind":"schema"},"objective":{"name":"sch"}}`)
	c.notified()
	results := c.batch("edit.patch_meaning",
		patchItem("capacity", "cap", "patch", map[string]any{"subjective": map[string]any{"tone": "new"}, "functional": map[string]any{"#root": map[string]any{"role": "r"}}},
			"semantic_patch", map[string]any{"operations": []any{
				map[string]any{"op": "test", "path": []any{"objective", "name"}, "value": "cap"},
				map[string]any{"op": "insert", "path": []any{"objective", "tags", 1}, "value": "b"},
				map[string]any{"op": "add", "path": []any{"objective", "description"}, "value": "d"},
				map[string]any{"op": "set", "path": []any{"objective", "name"}, "value": "cap"},
				map[string]any{"op": "remove", "path": []any{"objective", "tags"}, "value": "c"},
				map[string]any{"op": "delete", "path": []any{"objective", "old"}},
			}}),
		patchItem("schema", "sch", "patch_json", `{"objective":{"z":1,"a":2}}`),
		"skipped", patchItem("matter", "m", "patch", map[string]any{}), patchItem("capacity", "ghost", "patch", map[string]any{"objective": map[string]any{}}))
	expectItemErrors(t, results, [][2]string{{"ok"}, {"ok"}, {"refused", "unsupported_type"}, {"not_found", "not_found"}})
	text := c.read("capacity/cap.json")
	var doc map[string]any
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatal(err)
	}
	objective := doc["objective"].(map[string]any)
	if doc["subjective"].(map[string]any)["tone"] != "new" || fmt.Sprint(objective["description"]) != "[d]" ||
		len(objective["tags"].([]any)) != 2 || objective["tags"].([]any)[1] != "b" || objective["old"] != nil || doc["functional"] == nil {
		t.Fatalf("patched descriptor:\n%s", text)
	}
	order := []string{`"subjective"`, `"brique"`, `"objective"`, `"functional"`}
	for index := 1; index < len(order); index++ {
		if strings.Index(text, order[index-1]) > strings.Index(text, order[index]) {
			t.Fatalf("key order lost (%s before %s):\n%s", order[index], order[index-1], text)
		}
	}
	schema := c.read("schema/sch.json")
	if strings.Index(schema, `"z"`) > strings.Index(schema, `"a"`) {
		t.Fatalf("patch_json order lost:\n%s", schema)
	}
	if calls, hints := c.notified(); calls != 1 || len(hints) != 2 {
		t.Fatalf("%d notifications, hints %v", calls, hints)
	}
}

//brique:covers edit.patch_meaning | A failed semantic operation leaves the descriptor unchanged
//brique:covers edit.patch_meaning | Item errors: missing_name, invalid_payload, invalid_json, resolve_failed (invalid); invariants_failed
func TestEditPatchMeaningContractItemErrorsChangeNothing(t *testing.T) {
	c := newEditContract(t)
	c.put("capacity/cap.json", `{"brique":{"cap_name":"cap","kind":"dsl"},"objective":{"name":"cap"}}`)
	c.put("document/doc.json", `{"brique":{"kind":"document"}}`)
	c.put("capacity/broken.json", `[1]`)
	before := c.snapshot()
	results := c.batch("edit.patch_meaning",
		patchItem("capacity", ""), patchItem("capacity", "cap"),
		patchItem("capacity", "cap", "patch_json", `[1]`),
		patchItem("capacity", "cap", "semantic_patch", map[string]any{"operations": []any{
			map[string]any{"op": "set", "path": []any{"objective", "name"}, "value": "changed"},
			map[string]any{"op": "test", "path": []any{"objective", "name"}, "value": "never"}}}),
		patchItem("capacity", "broken", "patch", map[string]any{"objective": map[string]any{}}),
		patchItem("capacity", "a/b", "patch", map[string]any{"objective": map[string]any{}}),
		patchItem("document", "doc", "patch", map[string]any{"brique": map[string]any{"kind": "capacity"}}))
	expectItemErrors(t, results, [][2]string{{"invalid", "missing_name"}, {"invalid", "invalid_payload"}, {"invalid", "invalid_payload"},
		{"invalid", "invalid_payload"}, {"invalid", "invalid_json"}, {"invalid", "resolve_failed"}, {"invalid", "invariants_failed"}})
	c.unchanged(before, "a refused patch")
	if os.Geteuid() == 0 {
		return
	}
	if err := os.Chmod(filepath.Join(c.root, "capacity"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(filepath.Join(c.root, "capacity"), 0o755) })
	expectItemErrors(t, c.batch("edit.patch_meaning", patchItem("capacity", "cap", "patch", map[string]any{"objective": map[string]any{"name": "x"}})),
		[][2]string{{"internal", "write_failed"}})
	if !strings.Contains(c.read("capacity/cap.json"), `"name":"cap"`) {
		t.Fatal("a failed write replaced the descriptor")
	}
}

//brique:covers edit.get_element_template | Template resolution is read-only and uses the embedded engine template set.
//brique:covers edit.get_element_template | Only the explicitly supported item_type values can be resolved.
//brique:covers edit.get_element_template | descriptor_json (and dsl_reference_json) are only included when include_raw is true
//brique:covers edit.get_element_template | On success, edit.get_element_template returns the normalized element_kind and the parsed template object
//brique:covers edit.get_element_template | Template retrieval succeeds without mutating local context state.
//brique:covers edit.get_element_template | code invalid, reason "missing params" or missing_item_type
//brique:covers edit.get_element_template | code invalid, reason unsupported_item_type
func TestEditGetElementTemplateContract(t *testing.T) {
	c := newEditContract(t)
	before := c.snapshot()
	// Every supported type resolves: the embedded set loads and parses.
	for _, kind := range []string{"context", "capacity", "schema", "document", "matter", "structure", "message", "intention", "response"} {
		out := c.ok(c.call("edit.get_element_template", map[string]any{"item_type": " " + strings.ToUpper(kind) + " "}))
		if out[circulation.KeyElementKind] != kind || out[circulation.KeyTemplate] == nil || out[circulation.KeyDescriptorJSON] != nil {
			t.Fatalf("%s: %v", kind, out)
		}
	}
	raw := c.ok(c.call("edit.get_element_template", map[string]any{"item_type": "capacity", circulation.KeyIncludeRaw: true}))
	if text, _ := raw[circulation.KeyDescriptorJSON].(string); !json.Valid([]byte(text)) || raw["dsl_reference"] == nil {
		t.Fatalf("raw capacity template: %v", raw)
	}
	light := c.ok(c.call("edit.get_element_template", map[string]any{"item_type": "context", "resource_profile": "light"}))
	if light["resource_profile"] != "light" {
		t.Fatalf("context profile: %v", light["resource_profile"])
	}
	c.unchanged(before, "edit.get_element_template")
	c.fails(c.call("edit.get_element_template", nil), circulation.ValueCodeInvalid, circulation.ValueReasonMissingParams)
	c.fails(c.call("edit.get_element_template", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingItemType)
	c.fails(c.call("edit.get_element_template", map[string]any{"item_type": "widget"}), circulation.ValueCodeInvalid, circulation.ValueReasonUnsupportedItemType)
	c.fails(c.call("edit.get_element_template", map[string]any{"item_type": "context", "resource_profile": "huge"}), circulation.ValueCodeInvalid, "invalid_resource_profile")
	c.fails(c.call("edit.get_element_template", map[string]any{"item_type": "capacity", "resource_profile": "light"}), circulation.ValueCodeInvalid, "invalid_resource_profile")
}

//brique:covers edit.create | Structural edits (edit.create, edit.delete, edit.duplicate) of one Context never overlap
//brique:covers edit.delete | Structural edits (edit.create, edit.delete, edit.duplicate) of one Context never overlap
//brique:covers edit.duplicate | Structural edits (edit.create, edit.delete, edit.duplicate) of one Context never overlap
//brique:covers edit.patch_meaning | Structural edits (edit.create, edit.delete, edit.duplicate) of one Context never overlap
func TestEditContractConcurrentEditsLoseNothing(t *testing.T) {
	c := newEditContract(t)
	c.put("capacity/cap.json", `{"brique":{"cap_name":"cap","kind":"dsl"},"objective":{"name":"cap","tags":["seed"]}}`)
	c.batch("edit.create", item("type", "context", "name", "base"))
	const n = 16
	var wg sync.WaitGroup
	for index := 0; index < n; index++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			tag := fmt.Sprintf("t%02d", index)
			switch index % 4 {
			case 0:
				c.batch("edit.create", item("type", "context", "name", "kid"+tag))
			case 1:
				c.batch("edit.duplicate", dup("context", "base", "copy"+tag))
			default:
				c.batch("edit.patch_meaning", patchItem("capacity", "cap", "semantic_patch", map[string]any{"operations": []any{
					map[string]any{"op": "add", "path": []any{"objective", "tags"}, "value": tag}}}))
			}
		}(index)
	}
	wg.Wait()
	if children := c.children("context.json"); len(children) != 1+n/2 {
		t.Fatalf("parent list lost an update: %v", children)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(c.read("capacity/cap.json")), &doc); err != nil {
		t.Fatal(err)
	}
	if tags := doc["objective"].(map[string]any)["tags"].([]any); len(tags) != 1+n/2 {
		t.Fatalf("a concurrent patch was lost: %v", tags)
	}
}
