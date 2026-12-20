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

// Contract tests of read.state (engine/reflexive/capacity/read.state.json).

import (
	"sort"
	"strings"
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/shared"
)

func sortedKeys(m map[string]any) string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

//brique:covers read.state | read.state is strictly scoped to the current context.
//brique:covers read.state | When params.include is absent, all five sections are included
//brique:covers read.state | Unknown include keys are silently ignored.
//brique:covers read.state | All sections reflect live frame state at the moment of execution.
//brique:covers read.state | Returns a payload containing only the requested sections.
//brique:covers read.state | Each section reflects the current live runtime state of the context.
//brique:covers read.state | read.state does not fail once admitted
func TestReadStateContractReturnsTheRequestedLiveSections(t *testing.T) {
	c := newReflexiveContract(t)
	all := c.ok(c.call("read.state", nil))
	if got := sortedKeys(all); got != "context,families,interfaces,trace,wrappers" {
		t.Fatalf("default sections: %s", got)
	}
	context, _ := all[circulation.KeyContext].(map[string]any)
	if context[circulation.KeyContextId] != shared.RootContextID {
		t.Fatalf("context section: %v", context)
	}
	only := c.ok(c.call("read.state", map[string]any{circulation.KeyInclude: []any{" TRACE ", "bogus", 7}}))
	if got := sortedKeys(only); got != "trace" {
		t.Fatalf("include [trace, bogus]: %s", got)
	}
	if trace, _ := only[circulation.KeyTrace].(map[string]any); trace[configuration.KeyTraceEnabled] != false {
		t.Fatalf("trace section: %v", trace)
	}
	c.loop.frame.TraceEnabled = true // the next call sees the frame as it is then
	if trace, _ := c.ok(c.call("read.state", map[string]any{circulation.KeyInclude: []any{"trace"}}))[circulation.KeyTrace].(map[string]any); trace[configuration.KeyTraceEnabled] != true {
		t.Fatalf("trace section after the change: %v", trace)
	}
	if none := c.ok(c.call("read.state", map[string]any{circulation.KeyInclude: []any{"bogus"}})); len(none) != 0 {
		t.Fatalf("only unknown keys: %v", none)
	}
	// No wrapper registry and no interfaces: the sections are empty, the call succeeds.
	empty := c.ok(c.call("read.state", map[string]any{circulation.KeyInclude: []any{"wrappers", "interfaces"}}))
	if sortedKeys(empty) != "interfaces,wrappers" {
		t.Fatalf("sections without source: %v", empty)
	}
}
