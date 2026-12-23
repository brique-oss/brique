/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package reflexive

import (
	"strings"
	"testing"
)

// inOrder fails unless every marker appears in text, each after the previous one.
func inOrder(t *testing.T, text string, markers ...string) {
	t.Helper()
	last := -1
	for _, marker := range markers {
		at := strings.Index(text, marker)
		if at < 0 || at < last {
			t.Fatalf("%s is missing or out of order (%v):\n%s", marker, markers, text)
		}
		last = at
	}
}

//brique:covers edit.patch_meaning | semantic_patch_json is authoritative over semantic_patch when supplied
func TestEditPatchMeaningSemanticPatchJSONKeepsTheCallerOrder(t *testing.T) {
	c := newEditContract(t)
	c.put("capacity/cap.json", `{"brique":{"cap_name":"cap","kind":"dsl"},"objective":{"name":"cap","examples":[]},"functional":{"#root":{"role":"old"}}}`)
	c.notified()
	// The role first, as the template places it; nested objects in a deliberate, non-alphabetical order.
	results := c.batch("edit.patch_meaning",
		patchItem("capacity", "cap",
			"semantic_patch_json", `{"operations":[
				{"op":"set","path":["functional","#root"],"value":{"role":"r","inputs":{"zeta":1,"alpha":{"y":1,"b":2}},"outputs":{"payload":{}}}},
				{"op":"insert","path":["objective","examples",0],"value":{"title":"t","body":"b"}},
				{"op":"add","path":["objective","links"],"value":{"to":"x","from":"y"}}]}`,
			// semantic_patch_json wins: this patch would rename the capacity.
			"semantic_patch", map[string]any{"operations": []any{
				map[string]any{"op": "set", "path": []any{"objective", "name"}, "value": "other"}}}))
	expectItemErrors(t, results, [][2]string{{"ok"}})
	text := c.read("capacity/cap.json")
	inOrder(t, text, `"role": "r"`, `"inputs"`, `"zeta": 1`, `"alpha"`, `"y": 1`, `"b": 2`, `"outputs"`)
	inOrder(t, text, `"title"`, `"body"`)
	inOrder(t, text, `"to"`, `"from"`)
	if !strings.Contains(text, `"name": "cap"`) {
		t.Fatalf("semantic_patch applied although semantic_patch_json was supplied:\n%s", text)
	}

	before := c.snapshot()
	results = c.batch("edit.patch_meaning",
		patchItem("capacity", "cap", "semantic_patch_json", `[1]`),
		patchItem("capacity", "cap", "semantic_patch_json", `{"operations":[{"op":"set","path":["objective","name"]`),
		patchItem("capacity", "cap", "semantic_patch_json", `{"operations":[{"op":"set","path":["objective","name"],"value":"x"},{"op":"test","path":["objective","name"],"value":"never"}]}`))
	expectItemErrors(t, results, [][2]string{{"invalid", "invalid_payload"}, {"invalid", "invalid_payload"}, {"invalid", "invalid_payload"}})
	c.unchanged(before, "a refused semantic_patch_json")
}
