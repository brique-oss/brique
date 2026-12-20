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

// Contract tests of structure.create, structure.read, structure.patch, structure.clone,
// structure.derive and structure.delete (engine/matter/capacity/structure.*.json).

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

func (c *matterContract) structureDoc(id string) map[string]any {
	c.t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.root, structureDirName, id+".json"))
	if err != nil {
		c.t.Fatalf("structure %s: %v", id, err)
	}
	var doc map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		c.t.Fatalf("structure %s: %v", id, err)
	}
	return doc
}

func (c *matterContract) createStructure(id string, doc map[string]any) int64 {
	c.t.Helper()
	params := map[string]any{circulation.KeyStructure: doc}
	if id != "" {
		params[circulation.KeyStructureID] = id
	}
	out := c.ok(c.call("structure.create", params))
	revision, _ := out[circulation.KeyRevision].(int64)
	if revision <= 0 {
		c.t.Fatalf("structure.create %s: %v", id, out)
	}
	return revision
}

func structureRevision(doc map[string]any) int64 {
	brique, _ := doc[circulation.KeyBrique].(map[string]any)
	return shared.AnyToInt64(brique[circulation.KeyRevision])
}

//brique:covers structure.create | If structure_id is omitted, the capacity generates a fresh local structure identifier.
//brique:covers structure.create | The structure document remains opaque apart from ensuring a brique section
//brique:covers structure.create | Creation is local to the current context and cannot overwrite an existing catalog identity.
//brique:covers structure.create | On success, structure.create returns ok=true, the concrete structure_id, and the committed revision.
//brique:covers structure.create | Successful creation writes the structure JSON file and registers the new structure in the local runtime catalog.
//brique:covers structure.create | code refused, reason "element already exist"
//brique:covers structure.create | code invalid, reason "payload is invalid"
func TestStructureCreateContract(t *testing.T) {
	c := newMatterContract(t)
	out := c.ok(c.call("structure.create", map[string]any{circulation.KeyStructure: map[string]any{"layout": []any{"a", "b"}}}))
	id, _ := out[circulation.KeyStructureID].(string)
	revision, _ := out[circulation.KeyRevision].(int64)
	if out[circulation.KeyOK] != true || id == "" || revision <= 0 || !c.loop.catalogHasStructure(id) {
		t.Fatalf("create: %v", out)
	}
	doc := c.structureDoc(id)
	brique, _ := doc[circulation.KeyBrique].(map[string]any)
	if brique[circulation.KeyKind] != circulation.ValueEntryKindStructure || structureRevision(doc) != revision {
		t.Fatalf("brique section %v", brique)
	}
	if layout, _ := doc["layout"].([]any); len(layout) != 2 || layout[0] != "a" {
		t.Fatalf("the caller's document was not kept as is: %v", doc)
	}
	before := c.snapshot()
	c.fails(c.call("structure.create", map[string]any{circulation.KeyStructureID: id, circulation.KeyStructure: map[string]any{"x": 1}}),
		circulation.ValueCodeRefused, circulation.ValueReasonAlreadyExists)
	c.fails(c.call("structure.create", map[string]any{circulation.KeyStructureID: "nan", circulation.KeyStructure: map[string]any{"x": math.NaN()}}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPayload)
	c.unchanged(before, "a refused structure.create")
	if c.loop.catalogHasStructure("nan") {
		t.Fatal("an unencodable structure entered the catalog")
	}
}

//brique:covers structure.read | structure.read never mutates the addressed structure.
//brique:covers structure.read | Only descriptor sections are returned
//brique:covers structure.read | A successful response always includes structure_id and every requested descriptor section that could be read.
//brique:covers structure.read | The returned sections are assembled from the local catalog projection and structure descriptor file.
//brique:covers structure.read | code invalid, reason "structure id is missing"
//brique:covers structure.read | code refused, reason "structure id is unknown"
//brique:covers structure.read | code refused, reason "wrong kind element"
//brique:covers structure.read | code internal, reason "failure during IO operation" or code invalid, reason "payload is invalid"
func TestStructureReadContract(t *testing.T) {
	c := newMatterContract(t)
	c.createStructure("plan", map[string]any{circulation.KeyObjective: map[string]any{"name": "plan"},
		circulation.KeyFunctional: map[string]any{"role": "layout"}, "layout": []any{"secret body"}})
	before := c.snapshot()
	out := c.ok(c.call("structure.read", map[string]any{circulation.KeyStructureID: "plan"}))
	meaning, _ := out[circulation.KeyMeaning].(map[string]any)
	objective, _ := meaning[circulation.KeyObjective].(map[string]any)
	if out[circulation.KeyStructureID] != "plan" || objective["name"] != "plan" || out[circulation.KeyFunctional] == nil || out[circulation.KeyBrique] == nil {
		t.Fatalf("read: %v", out)
	}
	if _, leaked := out["layout"]; leaked {
		t.Fatalf("a non-descriptor section was returned: %v", out)
	}
	narrow := c.ok(c.call("structure.read", map[string]any{circulation.KeyStructureID: "plan", circulation.KeyWantMeaning: false,
		circulation.KeyWantFunctional: false}))
	if _, has := narrow[circulation.KeyMeaning]; has || narrow[circulation.KeyBrique] == nil {
		t.Fatalf("narrow read: %v", narrow)
	}
	c.unchanged(before, "a structure.read")
	c.fails(c.call("structure.read", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingStructureID)
	c.fails(c.call("structure.read", map[string]any{circulation.KeyStructureID: "ghost"}), circulation.ValueCodeRefused, circulation.ValueReasonUnknownStructure)
	c.loop.catalogSetStructure("odd", CatalogEntry{Brique: map[string]any{circulation.KeyKind: "matter"}})
	c.fails(c.call("structure.read", map[string]any{circulation.KeyStructureID: "odd"}), circulation.ValueCodeRefused, circulation.ValueReasonWrongKind)
	c.loop.catalogSetStructure("lost", CatalogEntry{Brique: map[string]any{circulation.KeyKind: circulation.ValueEntryKindStructure}})
	c.fails(c.call("structure.read", map[string]any{circulation.KeyStructureID: "lost"}), circulation.ValueCodeInternal, circulation.ValueReasonIOFailure)
	if err := os.WriteFile(filepath.Join(c.root, structureDirName, "plan.json"), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.fails(c.call("structure.read", map[string]any{circulation.KeyStructureID: "plan"}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPayload)
}

//brique:covers structure.patch | structure.patch only rewrites the descriptor of an existing local structure.
//brique:covers structure.patch | patches and semantic_patch operations are applied in order
//brique:covers structure.patch | When expected_revision or a legacy alias is supplied
//brique:covers structure.patch | On success, structure.patch returns ok=true, the structure_id, and the committed new revision.
//brique:covers structure.patch | Successful patching rewrites the local structure JSON file and refreshes the catalog projection.
func TestStructurePatchContractAppliesInOrderWithOneRevision(t *testing.T) {
	c := newMatterContract(t)
	revision := c.createStructure("plan", map[string]any{"functional": map[string]any{"title": "old"}})
	c.createStructure("other", map[string]any{"functional": map[string]any{"title": "kept"}})
	out := c.ok(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "plan", circulation.KeyExpectedRevision: revision,
		circulation.KeyPatches: []any{map[string]any{"path": []any{"functional", "title"}, "value": "first"}},
		circulation.KeySemanticPatch: map[string]any{"operations": []any{
			map[string]any{"op": "set", "path": []any{"functional", "title"}, "value": "second"},
			map[string]any{"op": "set", "path": []any{"functional", "count"}, "value": 2},
		}}}))
	next, _ := out[circulation.KeyRevision].(int64)
	if out[circulation.KeyOK] != true || out[circulation.KeyStructureID] != "plan" || next <= revision {
		t.Fatalf("patch: %v", out)
	}
	doc := c.structureDoc("plan")
	layout, _ := doc["functional"].(map[string]any)
	if layout["title"] != "second" || shared.AnyToInt64(layout["count"]) != 2 || structureRevision(doc) != next {
		t.Fatalf("patched document %v", doc)
	}
	if entry, _ := c.loop.catalogGetStructure("plan"); shared.AnyToInt64(entry.Brique[circulation.KeyRevision]) != next {
		t.Fatalf("catalog projection %v", entry.Brique)
	}
	if other := c.structureDoc("other")["functional"].(map[string]any); other["title"] != "kept" {
		t.Fatal("another structure was touched")
	}
}

//brique:covers structure.patch | At least one of patches or semantic_patch must carry a non-empty mutation intent.
//brique:covers structure.patch | code invalid, reason "structure id is missing"
//brique:covers structure.patch | code invalid, reason "request invalid" or "payload is invalid"
//brique:covers structure.patch | code invalid, reason "invalid patch for meaning update"
//brique:covers structure.patch | code refused, reason "invalid path"
//brique:covers structure.patch | code refused, reason "structure id is unknown"
//brique:covers structure.patch | code refused, reason "wrong kind element"
//brique:covers structure.patch | code refused, reason revision_mismatch
//brique:covers structure.patch | code internal, reason "failure during IO operation"
func TestStructurePatchContractRefusalsChangeNothing(t *testing.T) {
	c := newMatterContract(t)
	revision := c.createStructure("plan", map[string]any{"functional": map[string]any{"title": "old"}})
	set := []any{map[string]any{"path": []any{"functional", "title"}, "value": "new"}}
	before := c.snapshot()
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyPatches: set}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingStructureID)
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "plan"}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPayload)
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "plan", circulation.KeyPatches: []any{}}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPayload)
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "plan", circulation.KeyPatches: set, circulation.KeyExpectedRevision: "soon"}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "plan", circulation.KeySemanticPatch: map[string]any{"operations": "x"}}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPatch)
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "plan", circulation.KeyPatches: set,
		circulation.KeySemanticPatch: map[string]any{"operations": []any{map[string]any{"op": "explode"}}}}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPatch)
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "plan", circulation.KeyPatches: []any{
		map[string]any{"path": []any{"functional", "title", "deeper"}, "value": 1}}}), circulation.ValueCodeRefused, circulation.ValueReasonInvalidPath)
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "ghost", circulation.KeyPatches: set}), circulation.ValueCodeRefused, circulation.ValueReasonUnknownStructure)
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "plan", circulation.KeyPatches: set, circulation.KeyExpectedRevision: revision + 1}),
		circulation.ValueCodeRefused, circulation.ValueReasonRevisionMismatch)
	c.loop.catalogSetStructure("odd", CatalogEntry{Brique: map[string]any{circulation.KeyKind: "matter"}})
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "odd", circulation.KeyPatches: set}), circulation.ValueCodeRefused, circulation.ValueReasonWrongKind)
	c.unchanged(before, "a refused structure.patch")
	c.loop.catalogSetStructure("lost", CatalogEntry{Brique: map[string]any{circulation.KeyKind: circulation.ValueEntryKindStructure}})
	c.fails(c.call("structure.patch", map[string]any{circulation.KeyStructureID: "lost", circulation.KeyPatches: set}), circulation.ValueCodeInternal, circulation.ValueReasonIOFailure)
}

//brique:covers structure.clone | When cloning within the same context
//brique:covers structure.clone | When cloning to a different context
//brique:covers structure.clone | The source structure must already exist in the local runtime catalog before cloning begins.
//brique:covers structure.clone | Cloning duplicates the local descriptor only
//brique:covers structure.clone | On success, structure.clone returns ok=true, the source_structure_id, the concrete target_structure_id, and the committed revision of the target.
//brique:covers structure.clone | Successful cloning writes a new target structure descriptor and registers it in the local catalog.
//brique:covers structure.clone | code invalid, reason "structure id is missing"
//brique:covers structure.clone | code invalid, reason "payload is invalid" or "invalid patch for meaning update"
//brique:covers structure.clone | code refused, reason "structure id is unknown"
//brique:covers structure.clone | code refused, reason "element already exist"
//brique:covers structure.clone | code not_found, reason destination_not_found
//brique:covers structure.clone | code internal, reason "failure during IO operation"
func TestStructureCloneContract(t *testing.T) {
	c := newMatterContract(t)
	revision := c.createStructure("plan", map[string]any{"layout": []any{"a"}})
	c.createStructure("taken", map[string]any{})
	before := c.snapshot()
	c.fails(c.call("structure.clone", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingStructureID)
	c.fails(c.call("structure.clone", map[string]any{circulation.KeySourceStructureID: "plan", circulation.KeyTargetStructureID: "plan"}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPatch)
	c.fails(c.call("structure.clone", map[string]any{circulation.KeySourceStructureID: "ghost", circulation.KeyTargetStructureID: "x"}),
		circulation.ValueCodeRefused, circulation.ValueReasonUnknownStructure)
	c.fails(c.call("structure.clone", map[string]any{circulation.KeySourceStructureID: "plan", circulation.KeyTargetStructureID: "taken"}),
		circulation.ValueCodeRefused, circulation.ValueReasonAlreadyExists)
	c.fails(c.call("structure.clone", map[string]any{circulation.KeySourceStructureID: "plan", circulation.KeyTargetStructureID: "x",
		circulation.KeyDestinationCtxId: "/root/nowhere"}), circulation.ValueCodeNotFound, "destination_not_found")
	c.unchanged(before, "a refused structure.clone")

	out := c.ok(c.call("structure.clone", map[string]any{circulation.KeySourceStructureID: "plan", circulation.KeyTargetStructureID: "copy"}))
	cloned, _ := out[circulation.KeyRevision].(int64)
	if out[circulation.KeyOK] != true || out[circulation.KeySourceStructureID] != "plan" || out[circulation.KeyTargetStructureID] != "copy" || cloned <= 0 {
		t.Fatalf("clone: %v", out)
	}
	copyDoc := c.structureDoc("copy")
	if layout, _ := copyDoc["layout"].([]any); len(layout) != 1 || structureRevision(copyDoc) != cloned || !c.loop.catalogHasStructure("copy") {
		t.Fatalf("clone document %v", copyDoc)
	}
	if structureRevision(c.structureDoc("plan")) != revision {
		t.Fatal("the source changed")
	}
	if entries, _ := os.ReadDir(filepath.Join(c.root, matterDirName)); len(entries) != 0 {
		t.Fatalf("a structure clone wrote Matter files: %v", entries)
	}

	// Across contexts the same identifier names another structure.
	sub := filepath.Join(c.root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, shared.ContextDescriptorFilename), []byte(`{"brique":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	c.ok(c.call("structure.clone", map[string]any{circulation.KeySourceStructureID: "plan", circulation.KeyTargetStructureID: "plan",
		circulation.KeyDestinationCtxId: "/root/sub"}))
	if _, err := os.Stat(filepath.Join(sub, structureDirName, "plan.json")); err != nil {
		t.Fatalf("cross-context clone: %v", err)
	}

	c.loop.catalogSetStructure("lost", CatalogEntry{Brique: map[string]any{circulation.KeyKind: circulation.ValueEntryKindStructure}})
	c.fails(c.call("structure.clone", map[string]any{circulation.KeySourceStructureID: "lost", circulation.KeyTargetStructureID: "y"}),
		circulation.ValueCodeInternal, circulation.ValueReasonIOFailure)
}

//brique:covers structure.derive | If target_structure_id is omitted, the capacity generates a fresh local structure identifier.
//brique:covers structure.derive | The provided derived_from value is stored opaquely and not normalized by the engine.
//brique:covers structure.derive | Derivation creates a new structure entry rather than mutating an existing one.
//brique:covers structure.derive | On success, structure.derive returns ok=true, the concrete target_structure_id, and the committed revision.
//brique:covers structure.derive | Successful derivation writes the derived structure descriptor and registers it in the local catalog.
//brique:covers structure.derive | code refused, reason "element already exist"
//brique:covers structure.derive | code invalid, reason "payload is invalid"
func TestStructureDeriveContract(t *testing.T) {
	c := newMatterContract(t)
	c.createStructure("plan", map[string]any{})
	lineage := map[string]any{"from": "/root/elsewhere::plan", "note": 3}
	out := c.ok(c.call("structure.derive", map[string]any{circulation.KeyStructure: map[string]any{"layout": "v2"}, circulation.KeyDerivedFrom: lineage}))
	id, _ := out[circulation.KeyTargetStructureID].(string)
	revision, _ := out[circulation.KeyRevision].(int64)
	if out[circulation.KeyOK] != true || id == "" || id == "plan" || revision <= 0 || !c.loop.catalogHasStructure(id) {
		t.Fatalf("derive: %v", out)
	}
	doc := c.structureDoc(id)
	stored, _ := doc[circulation.KeyDerivedFrom].(map[string]any)
	if stored["from"] != "/root/elsewhere::plan" || shared.AnyToInt64(stored["note"]) != 3 || doc["layout"] != "v2" || structureRevision(doc) != revision {
		t.Fatalf("derived document %v", doc)
	}
	// The committed revision is the one a later guard compares against.
	c.ok(c.call("structure.patch", map[string]any{circulation.KeyStructureID: id, circulation.KeyExpectedRevision: revision,
		circulation.KeyPatches: []any{map[string]any{"path": []any{"functional", "role"}, "value": "derived"}}}))
	before := c.snapshot()
	c.fails(c.call("structure.derive", map[string]any{circulation.KeyTargetStructureID: "plan", circulation.KeyStructure: map[string]any{}}),
		circulation.ValueCodeRefused, circulation.ValueReasonAlreadyExists)
	c.fails(c.call("structure.derive", map[string]any{circulation.KeyTargetStructureID: "nan", circulation.KeyStructure: map[string]any{"x": math.Inf(1)}}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPayload)
	c.unchanged(before, "a refused structure.derive")
}

//brique:covers structure.delete | structure.delete operates on one local catalog identity only.
//brique:covers structure.delete | Runtime catalog presence is authoritative for deletion eligibility.
//brique:covers structure.delete | On success, structure.delete returns ok=true and echoes the deleted structure_id.
//brique:covers structure.delete | Successful deletion removes the structure from the runtime catalog even when filesystem cleanup is only best-effort.
//brique:covers structure.delete | code invalid, reason "structure id is missing"
//brique:covers structure.delete | code refused, reason "structure id is unknown"
func TestStructureDeleteContract(t *testing.T) {
	c := newMatterContract(t)
	c.createStructure("plan", map[string]any{})
	c.createStructure("kept", map[string]any{})
	c.fails(c.call("structure.delete", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingStructureID)
	c.fails(c.call("structure.delete", map[string]any{circulation.KeyStructureID: "ghost"}), circulation.ValueCodeRefused, circulation.ValueReasonUnknownStructure)
	out := c.ok(c.call("structure.delete", map[string]any{circulation.KeyStructureID: "plan"}))
	if out[circulation.KeyOK] != true || out[circulation.KeyStructureID] != "plan" || c.loop.catalogHasStructure("plan") || !c.loop.catalogHasStructure("kept") {
		t.Fatalf("delete: %v", out)
	}
	if _, err := os.Stat(filepath.Join(c.root, structureDirName, "plan.json")); !os.IsNotExist(err) {
		t.Fatalf("file left: %v", err)
	}
	// A catalog entry whose file is already gone is still deletable.
	c.loop.catalogSetStructure("lost", CatalogEntry{Brique: map[string]any{circulation.KeyKind: circulation.ValueEntryKindStructure}})
	c.ok(c.call("structure.delete", map[string]any{circulation.KeyStructureID: "lost"}))
	if c.loop.catalogHasStructure("lost") {
		t.Fatal("the catalog entry survived")
	}
}

//brique:covers structure.create | code internal, reason "failure during IO operation"
//brique:covers structure.derive | code internal, reason "failure during IO operation"
func TestStructureCreateAndDeriveContractReportUnwritableStorage(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	c := newMatterContract(t)
	c.createStructure("plan", map[string]any{})
	dir := filepath.Join(c.root, structureDirName)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	c.fails(c.call("structure.create", map[string]any{circulation.KeyStructureID: "next", circulation.KeyStructure: map[string]any{}}),
		circulation.ValueCodeInternal, circulation.ValueReasonIOFailure)
	c.fails(c.call("structure.derive", map[string]any{circulation.KeyTargetStructureID: "next", circulation.KeyStructure: map[string]any{}}),
		circulation.ValueCodeInternal, circulation.ValueReasonIOFailure)
	if c.loop.catalogHasStructure("next") {
		t.Fatal("an unwritten structure entered the catalog")
	}
}
