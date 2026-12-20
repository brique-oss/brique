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

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"brique_engine/engine/circulation"
)

// A capacity descriptor with notes for its callers and notes about how it works.
const invocationNotesDescriptor = `{"brique":{"cap_name":"noted.cap","kind":"dsl"},"objective":{"name":"noted.cap","description":"d"},` +
	`"functional":{"#root":{"role":"r","inputs":{"params":{"a":{"type":"string"}}},"outputs":{"payload":{"b":{"type":"string"}}},` +
	`"invocation_notes":["call it once per document","a is case sensitive"],"effects":{"e":"x"},` +
	`"transformation_contract":{"morphing":"m","notes":["implemented with a cache"]},"resolution":{"steps":[]}}}}`

var wantInvocationNotes = []any{"call it once per document", "a is case sensitive"}

//brique:covers read.meaning | When element_kind is capacity, functional.#root is reduced to {role, inputs, outputs, invocation_notes}
//brique:covers read.capacity | descriptor is reduced to the invoke view (role, inputs, outputs, invocation_notes) unless detail is 'full'
func TestTheInvokeViewCarriesTheInvocationNotesAndNotTheGeneralNotes(t *testing.T) {
	c := newReflexiveContract(t)
	c.put("capacity/noted.cap.json", invocationNotesDescriptor)
	c.loop.capacitySources = append([]fs.FS{fstest.MapFS{"capacity/noted.cap.json": {Data: []byte(invocationNotesDescriptor)}}}, c.loop.capacitySources...)

	resp := c.call("read.meaning", map[string]any{circulation.KeyInput: []any{
		meaningItem("capacity", "noted.cap", map[string]any{circulation.KeySections: []any{"functional"}}),
		meaningItem("capacity", "noted.cap", map[string]any{circulation.KeySections: []any{"functional"}, circulation.KeyDetailParam: "full"}),
	}})
	// The invoke view keeps the source order: the notes come after the outputs.
	raw, err := json.Marshal(resp.Payload)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !(strings.Index(text, `"outputs"`) < strings.Index(text, `"invocation_notes"`)) {
		t.Fatalf("read.meaning lost the source order: %s", text)
	}
	items := c.items(c.ok(resp))
	if len(items) != 2 {
		t.Fatalf("%d entries for 2 items", len(items))
	}
	meaningRoot := functionalRoot(t, "read.meaning invoke", items[0]["descriptor"])
	checkInvokeView(t, "read.meaning", meaningRoot)
	checkFullView(t, "read.meaning", functionalRoot(t, "read.meaning full", items[1]["descriptor"]))

	capacity := c.ok(c.call("read.capacity", map[string]any{"cap_name": "noted.cap"}))
	checkInvokeView(t, "read.capacity", functionalRoot(t, "read.capacity invoke", capacity["descriptor"]))
	full := c.ok(c.call("read.capacity", map[string]any{"cap_name": "noted.cap", circulation.KeyDetailParam: "full"}))
	checkFullView(t, "read.capacity", functionalRoot(t, "read.capacity full", full["descriptor"]))
}

func functionalRoot(t *testing.T, label string, descriptor any) map[string]any {
	t.Helper()
	object, _ := descriptor.(map[string]any)
	functional, _ := object[circulation.KeyFunctional].(map[string]any)
	root, ok := functional[circulation.KeyDSLRoot].(map[string]any)
	if !ok {
		t.Fatalf("%s: no functional.#root in %v", label, descriptor)
	}
	return root
}

func checkInvokeView(t *testing.T, capacity string, root map[string]any) {
	t.Helper()
	if keys := sortedKeys(root); keys != "inputs,invocation_notes,outputs,role" {
		t.Fatalf("%s invoke view keeps %s, want inputs,invocation_notes,outputs,role", capacity, keys)
	}
	if !reflect.DeepEqual(root[circulation.KeyInvocationNotes], wantInvocationNotes) {
		t.Fatalf("%s invocation_notes = %v", capacity, root[circulation.KeyInvocationNotes])
	}
}

func checkFullView(t *testing.T, capacity string, root map[string]any) {
	t.Helper()
	contract, _ := root["transformation_contract"].(map[string]any)
	if !reflect.DeepEqual(root[circulation.KeyInvocationNotes], wantInvocationNotes) || contract["notes"] == nil || root["effects"] == nil {
		t.Fatalf("%s full view: %v", capacity, root)
	}
}
