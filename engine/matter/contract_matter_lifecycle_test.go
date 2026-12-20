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

// Contract tests of matter.create, matter.derive, matter.clone and
// matter.delete (engine/matter/capacity/*.json).

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

func (c *matterContract) descriptor(id string) map[string]any {
	c.t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.root, matterDirName, id+matterDescriptorSuffix))
	if err != nil {
		c.t.Fatalf("descriptor %s: %v", id, err)
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber() // revisions exceed float64 precision
	if err := decoder.Decode(&doc); err != nil {
		c.t.Fatalf("descriptor %s: %v", id, err)
	}
	return doc
}

func (c *matterContract) inCatalog(id string) bool {
	_, ok := c.loop.catalogGetMatter(id)
	return ok
}

func (c *matterContract) exists(path string) bool {
	_, err := os.Stat(filepath.Join(c.root, matterDirName, path))
	return err == nil
}

//brique:covers matter.create | If matter_id is omitted, the capacity generates a fresh local matter identifier.
//brique:covers matter.create | When any canonical section is omitted, the engine adds it as an object
//brique:covers matter.create | When the resulting matter uses brique substance mode, the create path always leaves a local substance file
//brique:covers matter.create | The descriptor records engine-owned substance_size_bytes and, for lines framing, substance_line_count
//brique:covers matter.create | On success, matter.create returns ok=true, the concrete matter_id, and the committed revision stored in matter.json.
//brique:covers matter.create | Successful creation writes matter.json, updates the runtime catalog
func TestMatterCreateContractMaterializesACompleteMatter(t *testing.T) {
	c := newMatterContract(t)
	out := c.ok(c.call("matter.create", map[string]any{}))
	generated, _ := out[circulation.KeyMatterID].(string)
	if generated == "" || out[circulation.KeyOK] != true || !c.inCatalog(generated) {
		t.Fatalf("generated create: %v", out)
	}
	doc := c.descriptor(generated)
	for _, section := range []string{circulation.KeyObjective, circulation.KeySubjective, circulation.KeyFunctional, circulation.KeyBrique} {
		if _, ok := doc[section].(map[string]any); !ok {
			t.Fatalf("section %s is not an object: %v", section, doc)
		}
	}
	if shared.AnyToInt64(doc[circulation.KeyBrique].(map[string]any)[circulation.KeyRevision]) != out[circulation.KeyRevision] {
		t.Fatalf("returned revision %v is not the stored one %v", out[circulation.KeyRevision], doc[circulation.KeyBrique])
	}
	if !c.exists(generated + ".data") {
		t.Fatal("an empty brique Matter has no substance file")
	}
	c.createFramed("journal", "jsonl", circulation.ValueFramingLines, "one\ntwo\n")
	brique := c.descriptor("journal")[circulation.KeyBrique].(map[string]any)
	if shared.AnyToInt64(brique[circulation.KeySubstanceSizeBytes]) != 8 || shared.AnyToInt64(brique[circulation.KeySubstanceLineCount]) != 2 {
		t.Fatalf("engine-owned dimensions: %v", brique)
	}
	if c.substance("journal", "jsonl") != "one\ntwo\n" {
		t.Fatal("the payload was not written")
	}
}

//brique:covers matter.create | When the resulting matter does not use brique substance mode, payload materialization is refused.
//brique:covers matter.create | code refused, reason "invalid matter mode no payload allowed"
//brique:covers matter.create | code refused, reason "element already exist"
//brique:covers matter.create | code refused, reason payload_too_large
//brique:covers matter.create | code invalid, reason "payload is invalid"
func TestMatterCreateContractRefusals(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "one")
	before := c.snapshot()
	c.fails(c.call("matter.create", map[string]any{circulation.KeyMatterID: "wrapped", circulation.KeyPayload: "x",
		circulation.KeyMatter: map[string]any{circulation.KeyBrique: map[string]any{circulation.KeySubstanceMode: circulation.ValueModeWrapper}}}),
		circulation.ValueCodeRefused, circulation.ValueReasonModeForbidsPayloadIO)
	c.fails(c.call("matter.create", map[string]any{circulation.KeyMatterID: "notes"}),
		circulation.ValueCodeRefused, circulation.ValueReasonAlreadyExists)
	c.loop.inlineMaxBytes = 4
	c.fails(c.call("matter.create", map[string]any{circulation.KeyMatterID: "big", circulation.KeyPayload: "12345"}),
		circulation.ValueCodeRefused, circulation.ValueReasonPayloadTooLarge)
	c.fails(c.call("matter.create", map[string]any{circulation.KeyMatterID: "bad", circulation.KeyMatter: map[string]any{
		circulation.KeyBrique: map[string]any{circulation.KeySubstanceFraming: "pages"}}}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPayload)
	c.unchanged(before, "a refused create")
	if c.inCatalog("wrapped") || c.inCatalog("big") || c.inCatalog("bad") {
		t.Fatal("a refused create reached the catalog")
	}
}

//brique:covers matter.derive | If target_matter_id is omitted, the capacity generates a fresh local matter identifier.
//brique:covers matter.derive | derived_from is stored as a list of source strings
//brique:covers matter.derive | On success, matter.derive returns ok=true, the concrete matter_id of the derived target, and the committed revision.
//brique:covers matter.derive | Successful derivation writes matter.json, records the normalized lineage, and updates the local catalog.
//brique:covers matter.derive | Payload materialization follows the same brique-mode-only rule as matter.create.
//brique:covers matter.derive | code refused, reason "invalid matter mode no payload allowed"
func TestMatterDeriveContractRecordsTheLineage(t *testing.T) {
	c := newMatterContract(t)
	c.create("source", "txt", "base")
	for _, test := range []struct {
		given any
		want  []any
	}{
		{"source", []any{"source"}},
		{[]any{" a ", "", map[string]any{"context": "/root/x", "matter_id": "m1"}, 7}, []any{"a", "/root/x::m1"}},
		{map[string]any{"free": "form"}, nil},
	} {
		out := c.ok(c.call("matter.derive", map[string]any{circulation.KeyDerivedFrom: test.given, circulation.KeyPayload: "derived"}))
		id, _ := out[circulation.KeyMatterID].(string)
		if id == "" || out[circulation.KeyOK] != true || out[circulation.KeyRevision] == nil || !c.inCatalog(id) {
			t.Fatalf("derive: %v", out)
		}
		got, _ := c.descriptor(id)[circulation.KeyDerivedFrom].([]any)
		if len(got) != len(test.want) {
			t.Fatalf("derived_from %v stored as %v", test.given, got)
		}
		for i := range got {
			if got[i] != test.want[i] {
				t.Fatalf("derived_from %v stored as %v", test.given, got)
			}
		}
	}
	before := c.snapshot()
	c.fails(c.call("matter.derive", map[string]any{circulation.KeyTargetMatterID: "wrapped", circulation.KeyPayload: "x",
		circulation.KeyMatter: map[string]any{circulation.KeyBrique: map[string]any{circulation.KeySubstanceMode: circulation.ValueModeWrapper}}}),
		circulation.ValueCodeRefused, circulation.ValueReasonModeForbidsPayloadIO)
	c.unchanged(before, "a refused derive")
}

//brique:covers matter.derive | Optional source_guards validate local source snapshots without interpreting derived_from.
//brique:covers matter.derive | code refused, reason revision_mismatch
//brique:covers matter.derive | code refused, reason byte_size_mismatch
//brique:covers matter.derive | code refused, reason "matter id is unknown"
//brique:covers matter.derive | code refused, reason "element already exist"
//brique:covers matter.derive | code refused, reason payload_too_large
func TestMatterDeriveContractChecksItsSourceGuards(t *testing.T) {
	c := newMatterContract(t)
	revision := c.create("source", "txt", "base")
	guard := func(matter string, rev, size int64) map[string]any {
		return map[string]any{circulation.KeyTargetMatterID: "target", circulation.KeyDerivedFrom: "not-a-matter",
			circulation.KeySourceGuards: []any{map[string]any{circulation.KeyMatterID: matter,
				circulation.KeyExpectedRevision: rev, circulation.KeyExpectedByteSize: size}}}
	}
	before := c.snapshot()
	c.fails(c.call("matter.derive", guard("source", revision+1, 4)), circulation.ValueCodeRefused, circulation.ValueReasonRevisionMismatch)
	c.fails(c.call("matter.derive", guard("source", revision, 5)), circulation.ValueCodeRefused, "byte_size_mismatch")
	c.fails(c.call("matter.derive", guard("ghost", revision, 4)), circulation.ValueCodeRefused, circulation.ValueReasonUnknownMatter)
	c.fails(c.call("matter.derive", map[string]any{circulation.KeyTargetMatterID: "source"}), circulation.ValueCodeRefused, circulation.ValueReasonAlreadyExists)
	c.loop.inlineMaxBytes = 2
	c.fails(c.call("matter.derive", map[string]any{circulation.KeyTargetMatterID: "big", circulation.KeyPayload: "xyz"}),
		circulation.ValueCodeRefused, circulation.ValueReasonPayloadTooLarge)
	c.unchanged(before, "a refused derive")
	c.loop.inlineMaxBytes = 1 << 10
	// derived_from names no Matter: the guard alone is checked.
	c.ok(c.call("matter.derive", guard("source", revision, 4)))
}

//brique:covers matter.clone | When cloning within the same context
//brique:covers matter.clone | The source matter must already exist in the local runtime catalog before cloning begins.
//brique:covers matter.clone | Only brique-managed substance is duplicated as bytes
//brique:covers matter.clone | Source descriptor, committed dimensions, and substance are copied from one locked snapshot.
//brique:covers matter.clone | On success, matter.clone returns ok=true, the source_matter_id, and the concrete target_matter_id.
//brique:covers matter.clone | Successful cloning writes a new target matter descriptor
//brique:covers matter.clone | code invalid, reason "matter id is missing"
//brique:covers matter.clone | code invalid, reason "request invalid" or "payload is invalid"
//brique:covers matter.clone | code refused, reason "matter id is unknown"
//brique:covers matter.clone | code refused, reason "element already exist"
//brique:covers matter.clone | code refused, reason revision_mismatch
//brique:covers matter.clone | code refused, reason byte_size_mismatch
func TestMatterCloneContractCopiesOneSnapshot(t *testing.T) {
	c := newMatterContract(t)
	revision := c.create("source", "txt", "base")
	c.create("taken", "txt", "x")
	out := c.ok(c.call("matter.clone", map[string]any{circulation.KeySourceMatterID: "source", circulation.KeyTargetMatterID: "copy",
		circulation.KeyExpectedSourceRevision: revision, circulation.KeyExpectedSourceByteSize: int64(4)}))
	if out[circulation.KeyOK] != true || out[circulation.KeySourceMatterID] != "source" || out[circulation.KeyTargetMatterID] != "copy" || !c.inCatalog("copy") {
		t.Fatalf("clone: %v", out)
	}
	if c.substance("copy", "txt") != "base" {
		t.Fatal("the substance was not copied")
	}
	if size := shared.AnyToInt64(c.descriptor("copy")[circulation.KeyBrique].(map[string]any)[circulation.KeySubstanceSizeBytes]); size != 4 {
		t.Fatalf("committed size of the copy: %d", size)
	}
	// A wrapper-mode source is cloned as metadata only.
	c.loop.catalogSetMatter("wrapped", CatalogEntry{Brique: map[string]any{circulation.KeyKind: circulation.ValueEntryKindMatter, circulation.KeySubstanceMode: circulation.ValueModeWrapper}})
	if err := os.WriteFile(filepath.Join(c.root, matterDirName, "wrapped"+matterDescriptorSuffix),
		[]byte(`{"brique":{"substance_mode":"wrapper"},"objective":{},"subjective":{},"functional":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c.ok(c.call("matter.clone", map[string]any{circulation.KeySourceMatterID: "wrapped", circulation.KeyTargetMatterID: "wrapped-copy"}))
	if c.exists("wrapped-copy.data") {
		t.Fatal("a wrapper-mode clone got substance bytes")
	}
	before := c.snapshot()
	c.fails(c.call("matter.clone", map[string]any{circulation.KeyTargetMatterID: "x"}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterID)
	c.fails(c.call("matter.clone", map[string]any{circulation.KeySourceMatterID: "source", circulation.KeyTargetMatterID: "source"}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.clone", map[string]any{circulation.KeySourceMatterID: "ghost", circulation.KeyTargetMatterID: "x"}),
		circulation.ValueCodeRefused, circulation.ValueReasonUnknownMatter)
	c.fails(c.call("matter.clone", map[string]any{circulation.KeySourceMatterID: "source", circulation.KeyTargetMatterID: "taken"}),
		circulation.ValueCodeRefused, circulation.ValueReasonAlreadyExists)
	c.fails(c.call("matter.clone", map[string]any{circulation.KeySourceMatterID: "source", circulation.KeyTargetMatterID: "y",
		circulation.KeyExpectedSourceRevision: revision + 1}), circulation.ValueCodeRefused, circulation.ValueReasonRevisionMismatch)
	c.fails(c.call("matter.clone", map[string]any{circulation.KeySourceMatterID: "source", circulation.KeyTargetMatterID: "y",
		circulation.KeyExpectedSourceByteSize: int64(9)}), circulation.ValueCodeRefused, "byte_size_mismatch")
	c.unchanged(before, "a refused clone")
}

//brique:covers matter.delete | matter.delete operates on one local catalog identity only.
//brique:covers matter.delete | Catalog presence is authoritative for deletion eligibility
//brique:covers matter.delete | Every supplied revision or byte-size guard must match before any removal.
//brique:covers matter.delete | On success, matter.delete returns ok=true and echoes the deleted matter_id.
//brique:covers matter.delete | code invalid, reason "matter id is missing"
//brique:covers matter.delete | code refused, reason "matter id is unknown"
//brique:covers matter.delete | code refused, reason revision_mismatch
//brique:covers matter.delete | code refused, reason byte_size_mismatch
func TestMatterDeleteContractRemovesOneMatter(t *testing.T) {
	c := newMatterContract(t)
	revision := c.create("doomed", "txt", "bye")
	c.create("kept", "txt", "stay")
	before := c.snapshot()
	c.fails(c.call("matter.delete", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterID)
	c.fails(c.call("matter.delete", map[string]any{circulation.KeyMatterID: "ghost"}), circulation.ValueCodeRefused, circulation.ValueReasonUnknownMatter)
	c.fails(c.call("matter.delete", map[string]any{circulation.KeyMatterID: "doomed", circulation.KeyExpectedRevision: revision + 1}),
		circulation.ValueCodeRefused, circulation.ValueReasonRevisionMismatch)
	c.fails(c.call("matter.delete", map[string]any{circulation.KeyMatterID: "doomed", circulation.KeyExpectedByteSize: int64(99)}),
		circulation.ValueCodeRefused, "byte_size_mismatch")
	c.unchanged(before, "a refused delete")
	out := c.ok(c.call("matter.delete", map[string]any{circulation.KeyMatterID: "doomed", circulation.KeyExpectedRevision: revision}))
	if out[circulation.KeyOK] != true || out[circulation.KeyMatterID] != "doomed" || c.inCatalog("doomed") || c.exists("doomed.txt") {
		t.Fatalf("delete: %v", out)
	}
	if !c.inCatalog("kept") || c.substance("kept", "txt") != "stay" {
		t.Fatal("another Matter was touched")
	}
	// Files already gone: the catalog entry alone makes the Matter deletable.
	c.create("ghostly", "txt", "x")
	_ = os.Remove(filepath.Join(c.root, matterDirName, "ghostly.txt"))
	_ = os.Remove(filepath.Join(c.root, matterDirName, "ghostly"+matterDescriptorSuffix))
	c.ok(c.call("matter.delete", map[string]any{circulation.KeyMatterID: "ghostly"}))
	if c.inCatalog("ghostly") {
		t.Fatal("the catalog entry survived")
	}
}

//brique:covers matter.delete | The quarantine and pending-recovery guards
func TestMatterDeleteContractHonoursQuarantineAndPendingRecovery(t *testing.T) {
	c := newMatterContract(t)
	c.create("held", "txt", "keep")
	c.create("pending", "txt", "keep")
	c.loop.quarantined = map[string]string{"held": "unrecoverable journal"}
	matterRoot := filepath.Join(c.root, matterDirName)
	if err := writeMatterTransactionRecord(matterRoot, matterTransaction{Version: 1, MatterID: "pending", Op: "write"}); err != nil {
		t.Fatal(err)
	}
	before := c.snapshot()
	c.fails(c.call("matter.delete", map[string]any{circulation.KeyMatterID: "held"}), circulation.ValueCodeUnavailable, circulation.ValueReasonMatterQuarantined)
	c.fails(c.call("matter.delete", map[string]any{circulation.KeyMatterID: "pending"}), circulation.ValueCodeInternal, circulation.ValueReasonRecoveryPending)
	c.unchanged(before, "a guarded delete")
	if !c.inCatalog("held") || !c.inCatalog("pending") {
		t.Fatal("a guarded Matter left the catalog")
	}
}

//brique:covers matter.derive | code invalid, reason "request invalid" or "payload is invalid"
//brique:covers matter.delete | code invalid, reason "request invalid" or "payload is invalid"
func TestMatterDeriveAndDeleteContractRejectMalformedParameters(t *testing.T) {
	c := newMatterContract(t)
	c.create("source", "txt", "x")
	before := c.snapshot()
	c.fails(c.call("matter.derive", map[string]any{circulation.KeySourceMatterID: "source", circulation.KeySourceGuards: "x"}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.derive", map[string]any{circulation.KeySourceMatterID: "source", circulation.KeySourceGuards: []any{"x"}}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.delete", map[string]any{circulation.KeyMatterID: "source", circulation.KeyExpectedRevision: "abc"}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.delete", map[string]any{circulation.KeyMatterID: "source", circulation.KeyExpectedByteSize: "abc"}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.unchanged(before, "a malformed derive or delete")
}
