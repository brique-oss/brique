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

// Contract tests of matter.append (engine/matter/capacity/matter.append.json).

import (
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
)

//brique:covers matter.append | Bytes are canonical; line coordinates supplement them only in lines framing.
//brique:covers matter.append | Returns the new strictly greater revision and exact committed coordinates.
//brique:covers matter.append | All supplied guards must match under the per-matter write lock.
//brique:covers matter.append | The engine never parses JSONL or any other business format.
func TestMatterAppendContractReturnsExactCoordinates(t *testing.T) {
	c := newMatterContract(t)
	first := c.createFramed("bin", "data", circulation.ValueFramingBytes, "abc")
	out := c.ok(c.call("matter.append", map[string]any{circulation.KeyMatterID: "bin", circulation.KeyData: "de",
		circulation.KeyExpectedRevision: first, circulation.KeyExpectedByteSize: int64(3)}))
	second, _ := out[circulation.KeyRevision].(int64)
	if second <= first || out[circulation.KeyByteOffset] != int64(3) || out[circulation.KeyTotalBytes] != int64(5) {
		t.Fatalf("bytes append: %v (previous revision %d)", out, first)
	}
	if _, has := out[circulation.KeyLineOffset]; has {
		t.Fatalf("a bytes-framed append reports line coordinates: %v", out)
	}
	if c.substance("bin", "data") != "abcde" {
		t.Fatalf("substance %q", c.substance("bin", "data"))
	}

	revision := c.createFramed("log", "jsonl", circulation.ValueFramingLines, "{\"a\":1}\n")
	out = c.ok(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "not json {\nnor this\n",
		circulation.KeyExpectedRevision: revision, circulation.KeyExpectedLineCount: int64(1)}))
	if out[circulation.KeyByteOffset] != int64(8) || out[circulation.KeyLineOffset] != int64(1) ||
		out[circulation.KeyTotalLines] != int64(3) || out[circulation.KeyTotalBytes] != int64(28) {
		t.Fatalf("lines append: %v", out)
	}
}

//brique:covers matter.append | A non-empty line-framed substance and each appended block end with LF.
//brique:covers matter.append | code invalid, reason "request invalid" or "payload is invalid"
//brique:covers matter.append | code invalid, reason "matter id is missing"
//brique:covers matter.append | Any refusal or failure leaves no partially visible logical commit.
func TestMatterAppendContractRefusesMalformedAppends(t *testing.T) {
	c := newMatterContract(t)
	c.createFramed("log", "txt", circulation.ValueFramingLines, "one\n")
	c.createFramed("bin", "data", circulation.ValueFramingBytes, "abc")
	before := c.snapshot()
	c.fails(c.call("matter.append", map[string]any{circulation.KeyData: "x\n"}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterID)
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "two"}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPayload)
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "two\n", circulation.KeyHTTPData: true}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "bin", circulation.KeyData: "x", circulation.KeyExpectedLineCount: int64(0)}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "x\n", circulation.KeyExpectedByteSize: "many"}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.unchanged(before, "a malformed append")

	// A line-framed substance that does not end with LF cannot be extended.
	if err := os.WriteFile(filepath.Join(c.root, matterDirName, "log.txt"), []byte("one\nhalf"), 0o644); err != nil {
		t.Fatal(err)
	}
	before = c.snapshot()
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "two\n"}),
		circulation.ValueCodeRefused, circulation.ValueReasonInvalidPayload)
	c.unchanged(before, "an append to an unaligned substance")
}

//brique:covers matter.append | code refused, reason revision_mismatch
//brique:covers matter.append | code refused, reason byte_size_mismatch
//brique:covers matter.append | code refused, reason line_count_mismatch
//brique:covers matter.append | code refused, reason "matter id is not in the catalogue"
//brique:covers matter.append | code refused, reason payload_too_large
//brique:covers matter.append | code refused, reason "matter mode incompatible with write"
//brique:covers matter.append | Append is supported only for brique-managed substance.
func TestMatterAppendContractRefusalsChangeNothing(t *testing.T) {
	c := newMatterContract(t)
	revision := c.createFramed("log", "txt", circulation.ValueFramingLines, "one\n")
	c.loop.catalogSetMatter("wrapped", CatalogEntry{Brique: map[string]any{
		circulation.KeyKind: circulation.ValueEntryKindMatter, circulation.KeySubstanceMode: circulation.ValueModeWrapper,
	}})
	c.loop.inlineMaxBytes = 4
	before := c.snapshot()
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "x\n", circulation.KeyExpectedRevision: revision + 1}),
		circulation.ValueCodeRefused, circulation.ValueReasonRevisionMismatch)
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "x\n", circulation.KeyExpectedByteSize: int64(9)}),
		circulation.ValueCodeRefused, "byte_size_mismatch")
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "x\n", circulation.KeyExpectedLineCount: int64(5)}),
		circulation.ValueCodeRefused, "line_count_mismatch")
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "ghost", circulation.KeyData: "x\n"}),
		circulation.ValueCodeRefused, circulation.ValueReasonMatterNotInCatalog)
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "toolong\n"}),
		circulation.ValueCodeRefused, circulation.ValueReasonPayloadTooLarge)
	c.fails(c.call("matter.append", map[string]any{circulation.KeyMatterID: "wrapped", circulation.KeyData: "x\n"}),
		circulation.ValueCodeRefused, circulation.ValueReasonDataNotWritableInMode)
	c.unchanged(before, "a refused append")
}

//brique:covers matter.append | code unavailable, reason lease_unbound, outcome not_run
func TestMatterAppendContractAnUnboundLeaseDoesNothing(t *testing.T) {
	w, comm := newUnboundLeaseWorld(t, "before")
	got := w.callAsClosedBrowser(comm, "matter.append", map[string]any{circulation.KeyMatterID: "upload", circulation.KeyHTTPData: true})
	assertLeaseUnbound(t, w, got)
	if raw, err := os.ReadFile(filepath.Join(w.ctxDir, matterDirName, "upload.data")); err != nil || string(raw) != "before" {
		t.Fatalf("substance %q, %v", raw, err)
	}
}
