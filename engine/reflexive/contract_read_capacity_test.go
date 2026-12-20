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

// Contract tests of read.capacity (engine/reflexive/capacity/read.capacity.json).

import (
	"encoding/json"
	"io/fs"
	"testing"
	"testing/fstest"

	"brique_engine/engine/circulation"
)

//brique:covers read.capacity | Resolution is read-only and never modifies local context state.
//brique:covers read.capacity | The capacity name must exactly match a known engine capacity
//brique:covers read.capacity | cap_name is trimmed. Only the engine's own capacities are resolved
//brique:covers read.capacity | descriptor is reduced to the invoke view (role, inputs, outputs, invocation_notes) unless detail is 'full'
//brique:covers read.capacity | Returns cap_name and the parsed descriptor; descriptor_json only when include_raw is true.
//brique:covers read.capacity | code invalid, reason "missing params"
//brique:covers read.capacity | code not_found, reason capacity_not_found (details.cap_name)
func TestReadCapacityContractResolvesEngineCapacities(t *testing.T) {
	c := newReflexiveContract(t)
	c.put("capacity/local_cap.json", `{"brique":{"cap_name":"local_cap"},"functional":{"#root":{"role":"r"}}}`)
	before := c.snapshot()
	out := c.ok(c.call("read.capacity", map[string]any{"cap_name": "  matter.read  "}))
	descriptor, _ := out["descriptor"].(map[string]any)
	functional, _ := descriptor[circulation.KeyFunctional].(map[string]any)
	root, _ := functional[circulation.KeyDSLRoot].(map[string]any)
	if out["cap_name"] != "matter.read" || root[circulation.KeyRole] == nil || root["transformation_contract"] != nil || out["descriptor_json"] != nil {
		t.Fatalf("invoke view: %v", out)
	}
	for key := range root {
		if key != circulation.KeyRole && key != circulation.KeyInputs && key != circulation.KeyOutputs && key != circulation.KeyInvocationNotes {
			t.Fatalf("invoke view keeps %q", key)
		}
	}
	full := c.ok(c.call("read.capacity", map[string]any{"cap_name": "matter.read", circulation.KeyDetailParam: "full", circulation.KeyIncludeRaw: true}))
	fullRoot := full["descriptor"].(map[string]any)[circulation.KeyFunctional].(map[string]any)[circulation.KeyDSLRoot].(map[string]any)
	var raw map[string]any
	if fullRoot["transformation_contract"] == nil || json.Unmarshal([]byte(full["descriptor_json"].(string)), &raw) != nil {
		t.Fatalf("full view: %v", full)
	}
	// The raw source is complete even with the invoke view.
	reduced := c.ok(c.call("read.capacity", map[string]any{"cap_name": "matter.read", circulation.KeyIncludeRaw: true}))
	if reduced["descriptor_json"] != full["descriptor_json"] {
		t.Fatal("descriptor_json is not the full raw source")
	}
	c.unchanged(before, "read.capacity")

	c.fails(c.call("read.capacity", nil), circulation.ValueCodeInvalid, circulation.ValueReasonMissingParams)
	c.fails(c.call("read.capacity", map[string]any{"cap_name": "  "}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingParams)
	for _, name := range []string{"matter", "matter.*", "matter.rea", "local_cap"} {
		resp := c.call("read.capacity", map[string]any{"cap_name": name})
		c.fails(resp, circulation.ValueCodeNotFound, "capacity_not_found")
		if resp.Error.Details["cap_name"] != name {
			t.Fatalf("%s: details %v", name, resp.Error.Details)
		}
	}
}

//brique:covers read.capacity | code configuration, reason capacity_parse_failed
func TestReadCapacityContractReportsAnUnparsableDescriptor(t *testing.T) {
	c := newReflexiveContract(t)
	c.loop.capacitySources = append([]fs.FS{fstest.MapFS{"capacity/broken.cap.json": {Data: []byte("{not json")}}}, c.loop.capacitySources...)
	c.fails(c.call("read.capacity", map[string]any{"cap_name": "broken.cap"}), circulation.ValueCodeConfiguration, "capacity_parse_failed")
}
