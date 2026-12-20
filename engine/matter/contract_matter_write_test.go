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

package matter

// Contract tests of matter.write (engine/matter/capacity/matter.write.json).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"brique_engine/engine/circulation"
)

//brique:covers matter.write | matter.write targets exactly one existing cataloged matter
//brique:covers matter.write | A successful direct write returns ok=true, matter_id, and the committed revision.
//brique:covers matter.write | Every committed revision is strictly greater
func TestMatterWriteContractCommitsOneMatterWithAGreaterRevision(t *testing.T) {
	c := newMatterContract(t)
	first := c.create("notes", "txt", "one")
	c.create("other", "txt", "untouched")
	out := c.ok(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: "two"}))
	second, _ := out[circulation.KeyRevision].(int64)
	if out[circulation.KeyMatterID] != "notes" || out[circulation.KeyOK] != true || second <= first {
		t.Fatalf("payload %v, previous revision %d", out, first)
	}
	if c.substance("notes", "txt") != "two" || c.substance("other", "txt") != "untouched" {
		t.Fatal("the write did not touch exactly the addressed Matter")
	}
	// Two writes within the same clock tick still progress.
	third := c.ok(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: "three"}))[circulation.KeyRevision].(int64)
	if third <= second {
		t.Fatalf("revision %d after %d", third, second)
	}
	// A clock that moved backwards: the next revision is still above the current one.
	ahead := revNow() + int64(3600e9)
	if next, err := nextRevision(ahead); err != nil || next <= ahead {
		t.Fatalf("nextRevision(%d) = %d, %v", ahead, next, err)
	}
}

//brique:covers matter.write | When expected_revision is supplied, the current revision must match it
//brique:covers matter.write | code refused, reason revision_mismatch
func TestMatterWriteContractRefusesAStaleExpectedRevision(t *testing.T) {
	c := newMatterContract(t)
	revision := c.create("notes", "txt", "one")
	before := c.snapshot()
	c.fails(c.call("matter.write", map[string]any{
		circulation.KeyMatterID: "notes", circulation.KeyData: "two", circulation.KeyExpectedRevision: revision - 1,
	}), circulation.ValueCodeRefused, circulation.ValueReasonRevisionMismatch)
	c.unchanged(before, "a stale write")
	c.ok(c.call("matter.write", map[string]any{
		circulation.KeyMatterID: "notes", circulation.KeyData: "two", circulation.KeyExpectedRevision: revision,
	}))
}

//brique:covers matter.write | semantic_patch operations execute in declared order on a clone
//brique:covers matter.write | code invalid, reason "invalid patch for meaning update"
func TestMatterWriteContractAppliesASemanticPatchWholeOrNotAtAll(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "one")
	c.ok(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes", circulation.KeySemanticPatch: map[string]any{
		"operations": []any{
			map[string]any{"op": "set", "path": []any{"objective", "tags"}, "value": []any{"a", "b"}},
			map[string]any{"op": "set", "path": []any{"objective", "tags", 1}, "value": "c"},
		},
	}}))
	var doc map[string]any
	raw, err := os.ReadFile(filepath.Join(c.root, matterDirName, "notes"+matterDescriptorSuffix))
	if err != nil || json.Unmarshal(raw, &doc) != nil {
		t.Fatalf("descriptor: %v", err)
	}
	if tags, _ := doc["objective"].(map[string]any)["tags"].([]any); len(tags) != 2 || tags[1] != "c" {
		t.Fatalf("ordered patch with an array index: %v", doc["objective"])
	}
	before := c.snapshot()
	for name, operations := range map[string][]any{
		"a later failing op": {
			map[string]any{"op": "set", "path": []any{"objective", "first"}, "value": 1},
			map[string]any{"op": "test", "path": []any{"objective", "first"}, "value": 2},
		},
		"an unknown root": {map[string]any{"op": "set", "path": []any{"substance", "x"}, "value": 1}},
		"a malformed op":  {map[string]any{"op": "explode", "path": []any{"objective", "x"}}},
	} {
		c.fails(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes",
			circulation.KeySemanticPatch: map[string]any{"operations": operations}}),
			circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPatch)
		c.unchanged(before, name)
	}
}

//brique:covers matter.write | Payload bytes are writable only when the addressed matter remains in brique substance mode.
//brique:covers matter.write | code refused, reason "matter mode incompatible with write"
func TestMatterWriteContractWritesBytesOnlyInBriqueMode(t *testing.T) {
	c := newMatterContract(t)
	if err := os.MkdirAll(filepath.Join(c.root, matterDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	c.loop.catalogSetMatter("wrapped", CatalogEntry{Brique: map[string]any{
		circulation.KeyKind: circulation.ValueEntryKindMatter, circulation.KeySubstanceMode: circulation.ValueModeWrapper,
	}})
	before := c.snapshot()
	c.fails(c.call("matter.write", map[string]any{circulation.KeyMatterID: "wrapped", circulation.KeyData: "x"}),
		circulation.ValueCodeRefused, circulation.ValueReasonDataNotWritableInMode)
	c.unchanged(before, "a write in wrapper mode")
}

//brique:covers matter.write | code invalid, reason "matter id is missing"
//brique:covers matter.write | code refused, reason "no destination write defined operation canceled"
//brique:covers matter.write | code invalid, reason "request invalid" or "payload is invalid"
//brique:covers matter.write | code refused, reason "matter id is not in the catalogue"
func TestMatterWriteContractRefusesMalformedCallsWithoutChange(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "one")
	before := c.snapshot()
	c.fails(c.call("matter.write", map[string]any{circulation.KeyData: "x"}),
		circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterID)
	c.fails(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes"}),
		circulation.ValueCodeRefused, circulation.ValueReasonNoOpWrite)
	c.fails(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: "x", circulation.KeyHTTPData: true}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: "x", circulation.KeyExpectedSHA256: strings.Repeat("a", 64)}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.write", map[string]any{circulation.KeyMatterID: "absent", circulation.KeyData: "x"}),
		circulation.ValueCodeRefused, circulation.ValueReasonMatterNotInCatalog)
	c.unchanged(before, "a malformed write")
}

//brique:covers matter.write | code refused, reason payload_too_large
func TestMatterWriteContractRefusesInlineDataAboveTheLimit(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "one")
	c.loop.inlineMaxBytes = 8
	before := c.snapshot()
	c.fails(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: "123456789"}),
		circulation.ValueCodeRefused, circulation.ValueReasonPayloadTooLarge)
	c.unchanged(before, "an oversized write")
	c.ok(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: "12345678"}))
}

//brique:covers matter.write | A successful deferred write returns ok=true, matter_id, and an HTTP upload lease handle in http_data.
func TestMatterWriteContractDefersALargeWriteToAnUploadLease(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "one")
	out := c.ok(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyHTTPData: true}))
	handle, _ := out[circulation.KeyHTTPData].(SubstanceHTTPHandle)
	if out[circulation.KeyMatterID] != "notes" || out[circulation.KeyOK] != true || handle.Kind != "http" || handle.Method != "PUT" || handle.Tok == "" || handle.RID == "" {
		t.Fatalf("deferred write payload: %v", out)
	}
	if c.substance("notes", "txt") != "one" {
		t.Fatal("opening the lease changed the substance")
	}
}

//brique:covers matter.write | code unavailable, reason lease_unbound, outcome not_run
func TestMatterWriteContractAnUnboundLeaseDoesNothing(t *testing.T) {
	w, comm := newUnboundLeaseWorld(t, "before")
	got := w.callAsClosedBrowser(comm, "matter.write", map[string]any{circulation.KeyMatterID: "upload", circulation.KeyHTTPData: true})
	assertLeaseUnbound(t, w, got)
	if raw, err := os.ReadFile(filepath.Join(w.ctxDir, matterDirName, "upload.data")); err != nil || string(raw) != "before" {
		t.Fatalf("substance %q, %v", raw, err)
	}
}
