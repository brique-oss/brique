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

// Contract tests of read.document (engine/reflexive/capacity/read.document.json).

import (
	"strings"
	"testing"

	"brique_engine/engine/circulation"
)

func documentContract(t *testing.T) *reflexiveContract {
	c := newReflexiveContract(t)
	c.put("document/notes.json", `{"brique":{"file":"notes.md"}}`)
	c.put("document/notes.md", "hello document")
	c.put("document/away.json", `{"brique":{"ref":"https://example.invalid/doc"}}`)
	c.put("document/empty.json", `{"brique":{}}`)
	c.put("document/escape.json", `{"brique":{"file":"../../secret"}}`)
	c.put("document/lost.json", `{"brique":{"file":"lost.md"}}`)
	c.put("document/stray.md", "no descriptor")
	return c
}

//brique:covers read.document | Each requested document contributes one result entry preserving the requested name.
//brique:covers read.document | Document resolution is anchored by the descriptor under document/<name>.json
//brique:covers read.document | A document whose target is an external reference (kind ref) never has data
//brique:covers read.document | On success, total equals the number of returned result entries.
//brique:covers read.document | Each successful item returns ok=true and a target describing either a local content pointer or an external reference
//brique:covers read.document | Each failing item returns ok=false with error.code and error.details.reason
func TestReadDocumentContractAnswersEachItem(t *testing.T) {
	c := documentContract(t)
	before := c.snapshot()
	out := c.ok(c.call("read.document", map[string]any{circulation.KeyData: true, circulation.KeyItems: []any{
		map[string]any{"name": "notes"}, map[string]any{"name": "away"}, map[string]any{"name": ""},
		map[string]any{"name": "empty"}, map[string]any{"name": "ghost"}, map[string]any{"name": "escape"},
		map[string]any{"name": "lost"}, map[string]any{"name": "stray"}, map[string]any{"name": "a/b"}, "not an object",
	}}))
	items := c.items(out)
	if out[circulation.KeyTotal] != float64(len(items)) || len(items) != 9 {
		t.Fatalf("total %v for %d items", out[circulation.KeyTotal], len(items))
	}
	notes := items[0]
	target, _ := notes["target"].(map[string]any)
	data, _ := notes[circulation.KeyData].(map[string]any)
	if notes["ok"] != true || notes["name"] != "notes" || target["kind"] != "local" || target["rel"] != "document/notes.md" || data == nil {
		t.Fatalf("local document: %v", notes)
	}
	away := items[1]
	if target, _ := away["target"].(map[string]any); away["ok"] != true || target["kind"] != "ref" || target["ref"] != "https://example.invalid/doc" || away[circulation.KeyData] != nil {
		t.Fatalf("referenced document: %v", away)
	}
	want := [][2]string{{"invalid", "missing_name"}, {"invalid", "missing_content_pointer"}, {"not_found", "descriptor_not_found"},
		{"invalid", "invalid_content_path"}, {"not_found", "content_not_found"}, {"not_found", "descriptor_not_found"},
		{"not_found", "invalid_name"}}
	for index, expected := range want {
		item := items[index+2]
		code, reason := itemError(item)
		if item["ok"] != false || code != expected[0] || reason != expected[1] || item["target"] != nil {
			t.Errorf("item %d (%v): got %s/%s, want %s/%s", index+2, item["name"], code, reason, expected[0], expected[1])
		}
	}
	c.unchanged(before, "read.document")
}

//brique:covers read.document | data carries the content of the document as matter.read data carries the substance of a Matter
//brique:covers read.document | An item whose data_range is invalid returns ok=false, code invalid, reason invalid_request.
func TestReadDocumentContractDataIsInlineAndRanged(t *testing.T) {
	c := documentContract(t)
	c.put("document/big.json", `{"brique":{"file":"big.bin"}}`)
	c.put("document/big.bin", strings.Repeat("x", 300*1024))
	out := c.ok(c.call("read.document", map[string]any{circulation.KeyData: true, circulation.KeyItems: []any{
		map[string]any{"name": "notes", circulation.KeyDataRange: map[string]any{"unit": "bytes", "offset": 6, "length": 3}},
		map[string]any{"name": "big"},
		map[string]any{"name": "notes", circulation.KeyDataRange: map[string]any{"unit": "bytes", "offset": -1}},
	}}))
	items := c.items(out)
	ranged, _ := items[0][circulation.KeyData].(map[string]any)
	if ranged[circulation.KeyBytes] != "doc" || ranged[circulation.KeyTotalBytes] != float64(14) {
		t.Fatalf("ranged data: %v", ranged)
	}
	big, _ := items[1][circulation.KeyData].(map[string]any)
	if text, _ := big[circulation.KeyBytes].(string); len(text) != 256*1024 || big[circulation.KeyTotalBytes] != float64(300*1024) {
		t.Fatalf("large document: %d bytes given, total %v", len(text), big[circulation.KeyTotalBytes])
	}
	if code, reason := itemError(items[2]); items[2]["ok"] != false || code != "invalid" || reason != "invalid_request" {
		t.Fatalf("invalid range: %v", items[2])
	}
	// Without data and from a local caller, only the target is given.
	plain := c.items(c.ok(c.call("read.document", map[string]any{circulation.KeyItems: []any{map[string]any{"name": "notes"}}})))
	if plain[0][circulation.KeyData] != nil {
		t.Fatalf("data given unasked: %v", plain[0])
	}
}

//brique:covers read.document | A caller of another instance never receives a filesystem path of this machine
func TestReadDocumentContractAnotherInstanceGetsDataWithoutPath(t *testing.T) {
	c := documentContract(t)
	out := c.ok(c.callFrom(circulation.Address{Context: "@ext_partner:/root/peer", Type: circulation.ValueTypeUser}, "read.document",
		map[string]any{circulation.KeyItems: []any{map[string]any{"name": "notes"}}}))
	item := c.items(out)[0]
	target, _ := item["target"].(map[string]any)
	data, _ := item[circulation.KeyData].(map[string]any)
	if _, has := target["abs"]; has || data[circulation.KeyBytes] != "hello document" {
		t.Fatalf("external item: %v", item)
	}
	local := c.items(c.ok(c.call("read.document", map[string]any{circulation.KeyItems: []any{map[string]any{"name": "notes"}}})))[0]
	if target, _ := local["target"].(map[string]any); !strings.HasPrefix(target["abs"].(string), c.root) {
		t.Fatalf("a local caller lost the path: %v", local)
	}
}

//brique:covers read.document | code invalid, reason "invalid params"
func TestReadDocumentContractNeedsItems(t *testing.T) {
	c := documentContract(t)
	c.fails(c.call("read.document", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidParams)
	c.fails(c.call("read.document", map[string]any{circulation.KeyItems: "notes"}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidParams)
	c.fails(c.call("read.document", map[string]any{circulation.KeyItems: []any{}}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidParams)
	c.fails(c.call("read.document", map[string]any{circulation.KeyItems: []any{"notes"}}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidParams)
}
