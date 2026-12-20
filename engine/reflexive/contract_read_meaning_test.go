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

// Contract tests of read.meaning (engine/reflexive/capacity/read.meaning.json).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"brique_engine/engine/circulation"
)

// An element that cannot be read is reported in its item; an external caller
// learns the code, never the engine's error text, which names the machine's files.
//
//brique:covers read.meaning | Each failing item returns ok=false with error.code
func TestReadMeaningContractAnExternalCallerNeverSeesAFilesystemPath(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	f := newScopeFixture(t)
	descriptor := filepath.Join(f.root, "capacity", "cap_root.json")
	if err := os.Chmod(descriptor, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(descriptor, 0o644) })
	params := map[string]any{circulation.KeyInput: []any{map[string]any{
		circulation.KeyElementKind: "capacity", circulation.KeyElementName: "cap_root"}}}

	external := f.callHandlerOnly("everything", "read.meaning", params, f.loop.capReadMeaning)
	if text := fmt.Sprintf("%v", external.Payload); strings.Contains(text, f.root) || !strings.Contains(text, circulation.ValueCodeReadFail) {
		t.Fatalf("external answer: %s", text)
	}
	local := f.local("read.meaning", params, f.loop.capReadMeaning)
	if text := fmt.Sprintf("%v", local.Payload); !strings.Contains(text, "permission denied") {
		t.Fatalf("a local caller lost the detail: %s", text)
	}
}

func meaningContract(t *testing.T) *reflexiveContract {
	c := newReflexiveContract(t)
	c.put("capacity/do_it.json", `{"subjective":{"tone":"x"},"brique":{"cap_name":"do_it","kind":"dsl"},"objective":{"name":"do_it","description":"d"},`+
		`"functional":{"#root":{"role":"r","inputs":{"a":1},"outputs":{"b":2},"resolution":{"steps":[]},"transformation_contract":{"invariants":[]}}}}`)
	c.put("document/broken.json", `[1,2]`)
	return c
}

func meaningItem(kind, name string, extra map[string]any) map[string]any {
	item := map[string]any{circulation.KeyElementKind: kind, circulation.KeyElementName: name}
	for key, value := range extra {
		item[key] = value
	}
	return item
}

//brique:covers read.meaning | Each input item is handled independently and contributes one result entry.
//brique:covers read.meaning | brique is always included in the returned descriptor sections
//brique:covers read.meaning | Matter and structure descriptors are refused by Reflexive
//brique:covers read.meaning | When element_kind is capacity and functional is in the requested sections
//brique:covers read.meaning | When element_kind is capacity, functional.#root is reduced to {role, inputs, outputs, invocation_notes}
//brique:covers read.meaning | On success, the capacity returns result entries with ok=true
//brique:covers read.meaning | Per-item resolution failures remain encoded inside result entries
func TestReadMeaningContractFiltersEachItem(t *testing.T) {
	c := meaningContract(t)
	before := c.snapshot()
	out := c.ok(c.call("read.meaning", map[string]any{circulation.KeyInput: []any{
		meaningItem("capacity", "do_it", map[string]any{circulation.KeySections: []any{"objective"}}),
		meaningItem("capacity", "do_it", map[string]any{circulation.KeySections: []any{"functional"}}),
		meaningItem("capacity", "do_it", map[string]any{circulation.KeySections: []any{"functional"}, circulation.KeyIncludeResolution: true, circulation.KeyDetailParam: "full"}),
		meaningItem("matter", "m", nil), meaningItem("structure", "s", nil),
		"not an object", meaningItem("capacity", "ghost", nil), meaningItem("document", "broken", nil), meaningItem("capacity", "a/b", nil),
	}}))
	items := c.items(out)
	if len(items) != 9 {
		t.Fatalf("%d entries for 9 items", len(items))
	}
	first := items[0]
	descriptor, _ := first["descriptor"].(map[string]any)
	if first["ok"] != true || first[circulation.KeyElementKind] != "capacity" || first[circulation.KeyElementName] != "do_it" ||
		first[circulation.KeyPath] != "capacity/do_it.json" || sortedKeys(descriptor) != "brique,objective" {
		t.Fatalf("objective only: %v", first)
	}
	reduced := items[1]["descriptor"].(map[string]any)["functional"].(map[string]any)["#root"].(map[string]any)
	if sortedKeys(reduced) != "inputs,outputs,role" {
		t.Fatalf("invoke view: %v", reduced)
	}
	full := items[2]["descriptor"].(map[string]any)["functional"].(map[string]any)["#root"].(map[string]any)
	if full["resolution"] == nil || full["transformation_contract"] == nil {
		t.Fatalf("full view with resolution: %v", full)
	}
	want := []string{"resolve_failed", "resolve_failed", "invalid_item", "not_found", "invalid_json", "resolve_failed"}
	for index, code := range want {
		item := items[index+3]
		got, _ := itemError(item)
		if item["ok"] != false || got != code {
			t.Errorf("item %d: %v, want %s", index+3, item, code)
		}
	}
	c.unchanged(before, "read.meaning")
}

// The descriptor sections keep the order of the source file.
func TestReadMeaningContractKeepsTheSourceKeyOrder(t *testing.T) {
	c := meaningContract(t)
	resp := c.call("read.meaning", map[string]any{circulation.KeyInput: []any{
		meaningItem("capacity", "do_it", map[string]any{circulation.KeySections: []any{"objective", "subjective", "brique"}})}})
	raw, err := json.Marshal(resp.Payload)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !(strings.Index(text, `"subjective"`) < strings.Index(text, `"brique"`) && strings.Index(text, `"brique"`) < strings.Index(text, `"objective"`)) {
		t.Fatalf("source key order lost: %s", text)
	}
}

//brique:covers read.meaning | code invalid, reason "missing params"
func TestReadMeaningContractNeedsInput(t *testing.T) {
	c := meaningContract(t)
	c.fails(c.call("read.meaning", nil), circulation.ValueCodeInvalid, circulation.ValueReasonMissingParams)
	c.fails(c.call("read.meaning", map[string]any{circulation.KeyInput: []any{}}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingParams)
	c.fails(c.call("read.meaning", map[string]any{circulation.KeyInput: "do_it"}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingParams)
}
