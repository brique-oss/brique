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

// Contract tests of matter.read_batch, matter.exists and matter.stat
// (engine/matter/capacity/*.json).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

func batchRows(t *testing.T, out map[string]any) []map[string]any {
	t.Helper()
	raw, _ := json.Marshal(out[circulation.KeyResult])
	var rows []map[string]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatalf("result: %v", err)
	}
	return rows
}

//brique:covers matter.read_batch | The batch preserves the original identifier order after blank entries are discarded.
//brique:covers matter.read_batch | One failing item does not invalidate successful sibling items.
//brique:covers matter.read_batch | A successful batch response always returns result as one ordered list
//brique:covers matter.read_batch | Each successful item contains ok=true plus the requested readable sections
//brique:covers matter.read_batch | Per-item failures are reported inside result entries
func TestMatterReadBatchContractKeepsOrderAndIsolatesFailures(t *testing.T) {
	c := newMatterContract(t)
	c.create("b", "txt", "bee")
	c.create("a", "txt", "ay")
	before := c.snapshot()
	rows := batchRows(t, c.ok(c.call("matter.read_batch", map[string]any{
		"matter_ids": []any{"b", " ", "absent", "a"}, circulation.KeyReadMode: "data",
	})))
	if len(rows) != 3 {
		t.Fatalf("rows: %v", rows)
	}
	for i, want := range []string{"b", "absent", "a"} {
		if rows[i][circulation.KeyMatterID] != want {
			t.Fatalf("row %d is %v, want %s", i, rows[i][circulation.KeyMatterID], want)
		}
	}
	if rows[0][circulation.KeyOK] != true || rows[2][circulation.KeyOK] != true || rows[1][circulation.KeyOK] == true {
		t.Fatalf("ok flags: %v", rows)
	}
	if data, _ := rows[0][circulation.KeyData].(map[string]any); data[circulation.KeyBytes] != "bee" {
		t.Fatalf("first item data: %v", rows[0])
	}
	problem, _ := rows[1][circulation.KeyError].(map[string]any)
	if problem[circulation.KeyReason] != circulation.ValueReasonMatterNotInCatalog {
		t.Fatalf("failing item: %v", rows[1])
	}
	c.unchanged(before, "a batch read")
}

//brique:covers matter.read_batch | code invalid, reason "matter ids are missing"
func TestMatterReadBatchContractRefusesAnEmptyList(t *testing.T) {
	c := newMatterContract(t)
	for _, ids := range []any{nil, []any{}} {
		params := map[string]any{}
		if ids != nil {
			params["matter_ids"] = ids
		}
		c.fails(c.call("matter.read_batch", params), circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterIDs)
	}
}

//brique:covers matter.exists | matter.exists performs a catalog lookup only
//brique:covers matter.exists | The response is limited to the addressed matter identifier and a boolean existence answer.
//brique:covers matter.exists | A successful response always returns the requested matter_id and an exist boolean.
//brique:covers matter.exists | The response remains successful whether the catalog contains the matter or not.
//brique:covers matter.exists | matter.exists does not fail otherwise
//brique:covers matter.exists | code invalid, reason "matter id is missing"
func TestMatterExistsContractAnswersFromTheCatalogOnly(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "hello")
	// The files are gone, the catalog still names the Matter: exists answers from the catalog.
	if err := os.RemoveAll(filepath.Join(c.root, matterDirName)); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"notes": true, "absent": false} {
		out := c.ok(c.call("matter.exists", map[string]any{circulation.KeyMatterID: id}))
		if len(out) != 2 && len(out) != 3 || out[circulation.KeyMatterID] != id || out["exist"] != want {
			t.Fatalf("exists %s: %v", id, out)
		}
		for key := range out {
			if key != circulation.KeyMatterID && key != "exist" && key != circulation.KeyOK {
				t.Fatalf("exists %s returns more than its answer: %v", id, out)
			}
		}
	}
	c.fails(c.call("matter.exists", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterID)
}

//brique:covers matter.stat | matter.stat never returns substance bytes.
//brique:covers matter.stat | Byte size is canonical; line count is supplementary and only exists in lines framing.
//brique:covers matter.stat | Returns the current committed state.
func TestMatterStatContractReturnsDimensionsWithoutBytes(t *testing.T) {
	c := newMatterContract(t)
	c.createFramed("journal", "jsonl", circulation.ValueFramingLines, "one\ntwo\n")
	revision := c.createFramed("blob", "bin", circulation.ValueFramingBytes, "abcdef")
	lines := c.ok(c.call("matter.stat", map[string]any{circulation.KeyMatterID: "journal"}))
	if lines[circulation.KeyTotalBytes] != int64(8) || lines[circulation.KeyTotalLines] != int64(2) {
		t.Fatalf("lines stat: %v", lines)
	}
	bytes := c.ok(c.call("matter.stat", map[string]any{circulation.KeyMatterID: "blob"}))
	if bytes[circulation.KeyTotalBytes] != int64(6) || bytes[circulation.KeyRevision] != revision {
		t.Fatalf("bytes stat: %v", bytes)
	}
	if _, ok := bytes[circulation.KeyTotalLines]; ok {
		t.Fatalf("a bytes Matter has a line count: %v", bytes)
	}
	for _, out := range []map[string]any{lines, bytes} {
		if _, ok := out[circulation.KeyData]; ok {
			t.Fatalf("stat returned substance: %v", out)
		}
		if _, ok := out[circulation.KeyBytes]; ok {
			t.Fatalf("stat returned substance: %v", out)
		}
	}
}

//brique:covers matter.stat | code invalid, reason "matter id is missing"
//brique:covers matter.stat | code refused, reason "matter id is not in the catalogue"
//brique:covers matter.stat | code internal, reason "error with file system" or algorithm_robustness_failed
//brique:covers matter.stat | code invalid, reason "payload is invalid"
func TestMatterStatContractRefusals(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "hello")
	c.fails(c.call("matter.stat", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterID)
	c.fails(c.call("matter.stat", map[string]any{circulation.KeyMatterID: "absent"}),
		circulation.ValueCodeRefused, circulation.ValueReasonMatterNotInCatalog)
	// A missing substance file is not an error: the committed size is returned.
	if err := os.Remove(filepath.Join(c.root, matterDirName, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	if out := c.ok(c.call("matter.stat", map[string]any{circulation.KeyMatterID: "notes"})); out[circulation.KeyTotalBytes] != int64(5) {
		t.Fatalf("stat without substance file: %v", out)
	}
	descriptor := filepath.Join(c.root, matterDirName, "notes"+matterDescriptorSuffix)
	raw, err := os.ReadFile(descriptor)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	doc[circulation.KeyBrique].(map[string]any)[circulation.KeySubstanceFraming] = "pages"
	broken, _ := json.Marshal(doc)
	if err := os.WriteFile(descriptor, broken, 0o644); err != nil {
		t.Fatal(err)
	}
	c.fails(c.call("matter.stat", map[string]any{circulation.KeyMatterID: "notes"}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPayload)
	if err := os.Remove(descriptor); err != nil {
		t.Fatal(err)
	}
	c.fails(c.call("matter.stat", map[string]any{circulation.KeyMatterID: "notes"}), circulation.ValueCodeInternal, circulation.ValueReasonFilesystemError)
}

//brique:covers matter.read | Descriptor, committed dimensions, inline data, and lease creation are observed under one per-matter read lock.
//brique:covers matter.read_batch | Each item is read under its own per-matter read lock
//brique:covers matter.stat | Descriptor and substance metadata are observed under the matter read lock.
func TestMatterReadsAreCoherentUnderConcurrentWrites(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "a")
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 60; i++ {
			// Each write changes the size: a torn read would pair one size with other bytes.
			c.loop.capMatterWrite(circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
				IntentionID: "w-" + itoa(int64(i)), Params: map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: string(make([]byte, 1+i%7))},
			}})
		}
	}()
	check := func(label string, data map[string]any, brique map[string]any) {
		bytes, _ := data[circulation.KeyBytes].(string)
		if size := shared.AnyToInt64(brique[circulation.KeySubstanceSizeBytes]); size != int64(len(bytes)) {
			t.Fatalf("%s: descriptor says %d bytes, data holds %d", label, size, len(bytes))
		}
	}
	for i := 0; i < 60; i++ {
		out := c.ok(c.call("matter.read", map[string]any{circulation.KeyMatterID: "notes"}))
		data, _ := out[circulation.KeyData].(map[string]any)
		brique, _ := out[circulation.KeyBrique].(map[string]any)
		check("read", data, brique)
		rows := batchRows(t, c.ok(c.call("matter.read_batch", map[string]any{"matter_ids": []any{"notes"}})))
		rowData, _ := rows[0][circulation.KeyData].(map[string]any)
		rowBrique, _ := rows[0][circulation.KeyBrique].(map[string]any)
		check("batch", rowData, rowBrique)
		stat := c.ok(c.call("matter.stat", map[string]any{circulation.KeyMatterID: "notes"}))
		if total, _ := stat[circulation.KeyTotalBytes].(int64); total < 1 || total > 7 {
			t.Fatalf("stat: %v", stat)
		}
	}
	<-done
	// The writer's answers went to the same channel; drain them.
	for len(c.comm) > 0 {
		<-c.comm
	}
}
