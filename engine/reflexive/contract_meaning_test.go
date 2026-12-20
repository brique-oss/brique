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

// Contract tests of meaning.query, meaning.rebuild and meaning.update
// (engine/reflexive/capacity/meaning.*.json).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"brique_engine/engine/circulation"
)

func meaningIndexContract(t *testing.T) *reflexiveContract {
	c := newReflexiveContract(t)
	c.put("context.json", `{"brique":{"ctx_name":"root","children_list":["kid"]}}`)
	c.put("kid/context.json", `{"brique":{"ctx_name":"kid","children_list":[]}}`)
	c.put("capacity/alpha.json", `{"brique":{"cap_name":"alpha","kind":"dsl"},"objective":{"name":"alpha"},"functional":{"#root":{"role":"r"}},"subjective":{"tags":["x","y"]}}`)
	c.put("capacity/beta.json", `{"brique":{"cap_name":"beta","kind":"dsl"},"objective":{"name":"beta"},"functional":{"#root":{"role":"r"}},"subjective":{"tags":["y"]}}`)
	c.put("kid/capacity/gamma.json", `{"brique":{"cap_name":"gamma","kind":"dsl"},"objective":{"name":"gamma"},"functional":{"#root":{"role":"r"}},"subjective":{"tags":["x"]}}`)
	return c
}

func queryNames(c *reflexiveContract, params map[string]any) []string {
	c.t.Helper()
	names := []string{}
	for _, row := range c.items(c.ok(c.call("meaning.query", params))) {
		names = append(names, row["ctx_id"].(string)+"/"+row["name"].(string))
	}
	return names
}

//brique:covers meaning.query | meaning.query is root-only
//brique:covers meaning.rebuild | meaning.rebuild is root-only
//brique:covers meaning.update | meaning.update is root-only
//brique:covers meaning.query | code refused, reason not_root
//brique:covers meaning.rebuild | code refused, reason not_root
//brique:covers meaning.update | code refused, reason not_root
//brique:covers vocabulary.get | vocabulary.get is root-only.
//brique:covers vocabulary.get | code refused, reason not_root
//brique:covers vocabulary.query | code refused, reason not_root
//brique:covers vocabulary.patch | code refused, reason not_root
//brique:covers vocabulary.delete | code refused, reason not_root
func TestProjectionCapacitiesAreRootOnly(t *testing.T) {
	c := newReflexiveContractAt(t, "/root/kid")
	for _, capacity := range []string{"meaning.query", "meaning.rebuild", "meaning.update", "vocabulary.get", "vocabulary.query", "vocabulary.patch", "vocabulary.delete"} {
		c.fails(c.call(capacity, map[string]any{"sync": true, "file": "json", "axis": "objective", "path": "x", "patch": map[string]any{}}),
			circulation.ValueCodeRefused, "not_root")
	}
}

//brique:covers meaning.query | Returns the requested page of situated identities. An empty selection is successful.
//brique:covers meaning.query | ctx_mode=strict matches ctx_id exactly; subtree includes that Context and its descendants.
//brique:covers meaning.query | The ordering is deterministic
//brique:covers meaning.query | code invalid, reason invalid_filters
//brique:covers meaning.query | code invalid, reason invalid_order
//brique:covers meaning.query | code unavailable, reason db_open_failed or query_failed
//brique:covers meaning.rebuild | meaning.rebuild is root-only and treats filesystem descriptors as the authoritative source
//brique:covers meaning.rebuild | On success, meaning.rebuild returns rebuild counters plus the effective mode and duration_ms.
//brique:covers meaning.rebuild | code invalid, reason invalid_mode
func TestMeaningQueryAndRebuildContract(t *testing.T) {
	c := meaningIndexContract(t)
	c.fails(c.call("meaning.query", map[string]any{"element_kind": "capacity"}), circulation.ValueCodeUnavailable, "db_open_failed")
	out := c.ok(c.call("meaning.rebuild", map[string]any{}))
	if out["mode"] != "full" || out["total_elements_indexed"] == nil || out["duration_ms"] == nil {
		t.Fatalf("rebuild: %v", out)
	}
	tagged := func(mode string) map[string]any {
		return map[string]any{"element_kind": "capacity", "ctx_id": "/root", "ctx_mode": mode,
			"filters": []any{map[string]any{"path": "subjective.tags", "op": "EQ", "value": "x"}}}
	}
	if got := queryNames(c, tagged("strict")); !reflect.DeepEqual(got, []string{"/root/alpha"}) {
		t.Fatalf("strict: %v", got)
	}
	subtree := queryNames(c, tagged("subtree"))
	if len(subtree) != 2 || !reflect.DeepEqual(subtree, queryNames(c, tagged("subtree"))) {
		t.Fatalf("subtree or determinism: %v", subtree)
	}
	row := c.items(c.ok(c.call("meaning.query", tagged("strict"))))[0]
	if row["element_id"] != "ctx:/root:capacity:alpha" || row["element_type"] != "capacity" {
		t.Fatalf("situated identity: %v", row)
	}
	none := c.ok(c.call("meaning.query", map[string]any{"element_kind": "capacity", "filters": []any{map[string]any{"path": "subjective.tags", "op": "EQ", "value": "nobody"}}}))
	if rows, _ := none[circulation.KeyResult].([]any); len(rows) != 0 {
		t.Fatalf("empty selection: %v", none)
	}
	c.fails(c.call("meaning.query", map[string]any{"filters": "x"}), circulation.ValueCodeInvalid, "invalid_filters")
	c.fails(c.call("meaning.query", map[string]any{"order_by": "nope"}), circulation.ValueCodeInvalid, "invalid_order")
	c.fails(c.call("meaning.rebuild", map[string]any{"mode": "bad"}), circulation.ValueCodeInvalid, "invalid_mode")

	// The files decide: a descriptor removed from disk leaves the index at the next rebuild.
	if err := os.Remove(filepath.Join(c.root, "capacity", "alpha.json")); err != nil {
		t.Fatal(err)
	}
	c.ok(c.call("meaning.rebuild", map[string]any{"mode": "meaning-only"}))
	if got := queryNames(c, tagged("strict")); len(got) != 0 {
		t.Fatalf("a removed descriptor is still indexed: %v", got)
	}
}

//brique:covers meaning.update | Without params.sync, at least one of params.elements or params.context must be provided
//brique:covers meaning.update | code invalid, reason missing_params
//brique:covers meaning.update | With params.sync, the target set is discovered from disk
//brique:covers meaning.update | On success, a targeted meaning.update returns updated_elements_count
//brique:covers meaning.update | Elements that cannot be resolved or parsed are skipped rather than aborting the entire update transaction.
//brique:covers meaning.update | An element that cannot be indexed does not fail the call
func TestMeaningUpdateContract(t *testing.T) {
	c := meaningIndexContract(t)
	c.ok(c.call("meaning.rebuild", map[string]any{}))
	c.fails(c.call("meaning.update", map[string]any{}), circulation.ValueCodeInvalid, "missing_params")
	c.fails(c.call("meaning.update", map[string]any{"elements": []any{map[string]any{"ctx_id": "/root"}}}), circulation.ValueCodeInvalid, "missing_params")

	c.put("capacity/alpha.json", `{"brique":{"cap_name":"alpha","kind":"dsl"},"objective":{"name":"alpha"},"functional":{"#root":{"role":"r"}},"subjective":{"tags":["z"]}}`)
	c.put("capacity/broken.json", `{not json`)
	out := c.ok(c.call("meaning.update", map[string]any{"elements": []any{
		map[string]any{"ctx_id": "/root", "element_kind": "capacity", "name": "alpha"},
		map[string]any{"ctx_id": "/root", "element_kind": "capacity", "name": "broken"},
	}}))
	for _, key := range []string{"updated_elements_count", "removed_elements_count", "excluded_contexts", "failed_count", "failed_elements", "affected_vocab_paths", "duration_ms"} {
		if _, has := out[key]; !has {
			t.Fatalf("update payload lacks %s: %v", key, out)
		}
	}
	if out["failed_count"] != float64(1) {
		t.Fatalf("the unparsable element is not counted: %v", out)
	}
	byTag := map[string]any{"element_kind": "capacity", "ctx_id": "/root", "ctx_mode": "strict",
		"filters": []any{map[string]any{"path": "subjective.tags", "op": "EQ", "value": "z"}}}
	if got := queryNames(c, byTag); !reflect.DeepEqual(got, []string{"/root/alpha"}) {
		t.Fatalf("targeted update not visible: %v", got)
	}
	// A whole Context is refreshed with params.context.
	c.put("kid/capacity/gamma.json", `{"brique":{"cap_name":"gamma","kind":"dsl"},"objective":{"name":"gamma"},"functional":{"#root":{"role":"r"}},"subjective":{"tags":["z"]}}`)
	c.ok(c.call("meaning.update", map[string]any{"context": []any{"/root/kid"}}))
	byTag["ctx_mode"] = "subtree"
	if got := queryNames(c, byTag); len(got) != 2 {
		t.Fatalf("context update not visible: %v", got)
	}
	// With sync, changes on disk are found without naming them.
	c.put("capacity/delta.json", `{"brique":{"cap_name":"delta","kind":"dsl"},"objective":{"name":"delta"},"functional":{"#root":{"role":"r"}},"subjective":{"tags":["z"]}}`)
	synced := c.ok(c.call("meaning.update", map[string]any{"sync": true, "verify": true}))
	if synced["added"] != float64(1) {
		raw, _ := json.Marshal(synced)
		t.Fatalf("sync: %s", raw)
	}
}

//brique:covers meaning.rebuild | Projection database replacement is staged and atomically swapped on success.
//brique:covers meaning.rebuild | code internal, with the failing step as reason
func TestMeaningRebuildAndUpdateFailuresKeepThePublishedGeneration(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	c := meaningIndexContract(t)
	c.ok(c.call("meaning.rebuild", map[string]any{}))
	projection := filepath.Join(c.root, projectionDirName)
	pointer := c.read(projectionDirName + "/meaning.current")
	all := map[string]any{"element_kind": "capacity", "ctx_id": "/root", "ctx_mode": "subtree"}
	published := queryNames(c, all)

	c.put("capacity/alpha.json", `{"brique":{"cap_name":"alpha","kind":"dsl"},"objective":{"name":"alpha"},"subjective":{"tags":["changed"]}}`)
	c.put("capacity/epsilon.json", `{"brique":{"cap_name":"epsilon","kind":"dsl"},"objective":{"name":"epsilon"}}`)
	if err := os.Chmod(projection, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(projection, 0o755) })
	resp := c.call("meaning.rebuild", map[string]any{})
	// The reason names the step that failed (scan_failed, index_failed…), not a generic error.
	if reason, _ := resp.Error.Details[circulation.KeyReason].(string); resp.Status != circulation.ValueStatusError ||
		resp.Error.Code != circulation.ValueCodeInternal || !strings.HasSuffix(reason, "_failed") {
		t.Fatalf("rebuild on an unwritable projection: %+v", resp)
	}
	if err := os.Chmod(projection, 0o755); err != nil {
		t.Fatal(err)
	}
	if c.read(projectionDirName+"/meaning.current") != pointer {
		t.Fatal("a failed rebuild moved the published generation")
	}
	if got := queryNames(c, all); !reflect.DeepEqual(got, published) {
		t.Fatalf("the published projection changed: %v, was %v", got, published)
	}
}

//brique:covers meaning.update | code internal, reason mkdir_failed or scan_failed
func TestMeaningUpdateContractCommitsRowsBeforeTheVocabularyFiles(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	c := meaningIndexContract(t)
	c.ok(c.call("meaning.rebuild", map[string]any{}))
	projection := filepath.Join(c.root, projectionDirName)
	changed := map[string]any{"element_kind": "capacity", "filters": []any{map[string]any{"path": "subjective.tags", "op": "EQ", "value": "changed"}}}
	queryNames(c, changed) // the pooled connection holds the database open
	c.put("capacity/alpha.json", `{"brique":{"cap_name":"alpha","kind":"dsl"},"objective":{"name":"alpha"},"subjective":{"tags":["changed"]}}`)
	if err := os.Chmod(projection, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(projection, 0o755) })
	c.fails(c.call("meaning.update", map[string]any{"context": []any{"/root"}}), circulation.ValueCodeInternal, "vocab_finalize_failed")
	if err := os.Chmod(projection, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := queryNames(c, changed); len(got) != 1 {
		t.Fatalf("the committed meaning rows: %v", got)
	}
	if strings.Contains(c.read(projectionDirName+"/vocabulary.json"), "changed") {
		t.Fatal("the vocabulary file was refreshed despite the failure")
	}
	c.ok(c.call("meaning.update", map[string]any{"sync": true, "verify": true}))
	c.ok(c.call("meaning.update", map[string]any{"context": []any{"/root"}}))
	if !strings.Contains(c.read(projectionDirName+"/vocabulary.json"), "changed") {
		t.Fatal("the next pass did not bring the vocabulary up to date")
	}
}

//brique:covers meaning.update | code unavailable, reason db_open_failed, tx_begin_failed or tx_commit_failed
func TestMeaningUpdateContractAnUnreadableProjectionIsUnavailable(t *testing.T) {
	c := meaningIndexContract(t)
	c.put(projectionDirName+"/meaning.current", "meaning.1.sqlite")
	garbage := strings.Repeat("this is not a database ", 8)
	c.put(projectionDirName+"/meaning.1.sqlite", garbage)
	c.fails(c.call("meaning.update", map[string]any{"context": []any{"/root"}}), circulation.ValueCodeUnavailable, "db_open_failed")
	if c.read(projectionDirName+"/meaning.1.sqlite") != garbage {
		t.Fatal("the failed update wrote into the projection")
	}
}
