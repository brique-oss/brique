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

// Contract tests of vocabulary.get, vocabulary.query, vocabulary.patch and
// vocabulary.delete (engine/reflexive/capacity/vocabulary.*.json).

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"brique_engine/engine/circulation"
)

// Values the vocabulary policy keeps or drops.
const (
	vocabKept       = "zephyr moods"
	vocabURL        = "https://example.com/zephyr"
	vocabFilePath   = "/usr/local/zephyr/file.txt"
	vocabUUID       = "123e4567-e89b-12d3-a456-426614174000"
	vocabHex        = "0123456789abcdef0123456789abcdef"
	vocabMultiline  = "zephyr\nsecond line"
	vocabPathMarker = "zephyrcategory"
)

var vocabLong = strings.Repeat("z", 121)

func vocabularyContract(t *testing.T) *reflexiveContract {
	c := meaningIndexContract(t)
	c.put("capacity/delta.json", `{"brique":{"cap_name":"delta","kind":"dsl"},"objective":{"name":"delta"},`+
		`"functional":{"#root":{"role":"r"}},"subjective":{"zephyrcategory":{"labels":["`+vocabKept+`","`+vocabURL+`","`+vocabFilePath+`","`+vocabUUID+`","`+vocabHex+`","`+vocabLong+`"]}}}`)
	return c
}

func (c *reflexiveContract) vocabularyFiles() (string, string) {
	c.t.Helper()
	return c.read(projectionDirName + "/vocabulary.json"), c.read(projectionDirName + "/vocabulary.llm.txt")
}

func encodeJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func assertVocabularyPolicy(t *testing.T, what, text string) {
	t.Helper()
	for _, dropped := range []string{vocabURL, vocabFilePath, vocabUUID, vocabHex, vocabLong, "second line", `"name"`} {
		if strings.Contains(text, dropped) {
			t.Fatalf("%s keeps %q, which the policy drops: %s", what, dropped, text)
		}
	}
}

//brique:covers vocabulary.get | code unavailable, reason vocabulary_unavailable
//brique:covers vocabulary.query | code unavailable, reason vocabulary_unavailable
//brique:covers vocabulary.get | vocabulary.get reads the selected materialized vocabulary artifact without mutating projection state.
//brique:covers vocabulary.get | Both artifacts expose only the brique, objective, functional, and subjective semantic axes.
//brique:covers vocabulary.get | The json file applies the same generic semantic-path and compact-value policy
//brique:covers vocabulary.get | The llm file is a text-only hierarchical path map
//brique:covers vocabulary.get | On success with file=json
//brique:covers vocabulary.get | On success with file=llm
//brique:covers vocabulary.get | code invalid, reason invalid_file
func TestVocabularyGetContract(t *testing.T) {
	c := vocabularyContract(t)
	c.fails(c.call("vocabulary.get", map[string]any{}), circulation.ValueCodeUnavailable, "vocabulary_unavailable")
	c.fails(c.call("vocabulary.get", map[string]any{"file": "llm"}), circulation.ValueCodeUnavailable, "vocabulary_llm_unavailable")
	c.fails(c.call("vocabulary.query", map[string]any{"axis": "subjective"}), circulation.ValueCodeUnavailable, "vocabulary_unavailable")

	c.ok(c.call("meaning.rebuild", map[string]any{}))
	before := c.snapshot()
	jsonFile, llmFile := c.vocabularyFiles()

	out := c.ok(c.call("vocabulary.get", map[string]any{}))
	vocab, _ := out["vocabulary"].(map[string]any)
	if out["file"] != "json" || vocab == nil {
		t.Fatalf("file=json payload: %v", out)
	}
	for axis := range vocab {
		switch axis {
		case circulation.KeyBrique, circulation.KeyObjective, circulation.KeyFunctional, circulation.KeySubjective:
		default:
			t.Fatalf("the vocabulary exposes the axis %q: %v", axis, vocab)
		}
	}
	if !strings.Contains(jsonFile, vocabKept) {
		t.Fatalf("the short multiword value is missing: %s", jsonFile)
	}
	assertVocabularyPolicy(t, "vocabulary.json", jsonFile)
	assertVocabularyPolicy(t, "vocabulary.get", encodeJSON(t, vocab))

	llm := c.ok(c.call("vocabulary.get", map[string]any{"file": "llm"}))
	content, _ := llm["content"].(string)
	if llm["file"] != "llm" || content != llmFile {
		t.Fatalf("file=llm payload: %v", llm)
	}
	if !strings.Contains(content, vocabPathMarker) || strings.Contains(content, vocabKept) {
		t.Fatalf("the llm map must carry paths without values: %s", content)
	}
	for _, alias := range []string{"TXT", " text ", "Llm"} {
		if got := c.ok(c.call("vocabulary.get", map[string]any{"file": alias})); got["file"] != "llm" {
			t.Fatalf("file=%q: %v", alias, got)
		}
	}
	c.fails(c.call("vocabulary.get", map[string]any{"file": "xml"}), circulation.ValueCodeInvalid, "invalid_file")
	c.unchanged(before, "vocabulary.get")
}

//brique:covers vocabulary.get | code unavailable, reason vocabulary_unavailable
//brique:covers vocabulary.query | code unavailable, reason vocabulary_unavailable
func TestVocabularyGetAndQueryContractAnUnreadableVocabularyIsAnInternalFailure(t *testing.T) {
	c := vocabularyContract(t)
	c.ok(c.call("meaning.rebuild", map[string]any{}))
	c.put(projectionDirName+"/vocabulary.json", `{not json`)
	c.fails(c.call("vocabulary.get", map[string]any{}), circulation.ValueCodeInternal, "vocabulary_read_failed")
	c.fails(c.call("vocabulary.query", map[string]any{"axis": "subjective"}), circulation.ValueCodeInternal, "vocabulary_read_failed")

	llm := filepath.Join(c.root, projectionDirName, "vocabulary.llm.txt")
	if err := os.Remove(llm); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(llm, 0o755); err != nil {
		t.Fatal(err)
	}
	c.fails(c.call("vocabulary.get", map[string]any{"file": "llm"}), circulation.ValueCodeInternal, "vocabulary_llm_read_failed")
}

//brique:covers vocabulary.query | vocabulary.query is root-only and reads the derived global vocabulary projection.
//brique:covers vocabulary.query | The projection exposes only paths rooted at brique, objective, functional, or subjective
//brique:covers vocabulary.query | Exactly one of the four axes is required.
//brique:covers vocabulary.query | An absent path returns the complete axis
//brique:covers vocabulary.query | params.path is relative to params.axis
//brique:covers vocabulary.query | The complete selection, including retained values, is returned without mutating projection state.
//brique:covers vocabulary.query | On success, vocabulary.query returns payload.axis, payload.path, and payload.vocabulary
//brique:covers vocabulary.query | An empty vocabulary object is a valid successful result
//brique:covers vocabulary.query | code invalid, reason invalid_axis
//brique:covers vocabulary.query | code invalid, reason invalid_path
func TestVocabularyQueryContract(t *testing.T) {
	c := vocabularyContract(t)
	c.ok(c.call("meaning.rebuild", map[string]any{}))
	before := c.snapshot()
	whole := c.ok(c.call("vocabulary.get", map[string]any{}))["vocabulary"].(map[string]any)

	axis := c.ok(c.call("vocabulary.query", map[string]any{"axis": "subjective"}))
	if axis["axis"] != "subjective" || axis["path"] != "" || !reflect.DeepEqual(axis["vocabulary"], whole["subjective"]) {
		t.Fatalf("complete axis: %v", axis)
	}
	assertVocabularyPolicy(t, "vocabulary.query", encodeJSON(t, axis["vocabulary"]))
	sub := c.ok(c.call("vocabulary.query", map[string]any{"axis": "subjective", "path": vocabPathMarker}))
	want := whole["subjective"].(map[string]any)[vocabPathMarker]
	if sub["path"] != vocabPathMarker || !reflect.DeepEqual(sub["vocabulary"], want) {
		t.Fatalf("subtree: %v, want %v", sub, want)
	}
	labels, _ := want.(map[string]any)["labels"].([]any)
	if !reflect.DeepEqual(labels, []any{vocabKept}) {
		t.Fatalf("the subtree must keep its retained leaf values: %v", want)
	}

	c.fails(c.call("vocabulary.query", map[string]any{"axis": "subjective", "path": "tags.x"}), circulation.ValueCodeNotFound, "path_not_found")
	c.unchanged(before, "vocabulary.query")

	// An axis without content is an empty object, not an error.
	c.put(projectionDirName+"/vocabulary.json", `{"subjective":{"tags":["x"]}}`)
	empty := c.ok(c.call("vocabulary.query", map[string]any{"axis": "functional"}))
	if v, ok := empty["vocabulary"].(map[string]any); !ok || len(v) != 0 {
		t.Fatalf("empty axis: %v", empty)
	}

	for _, bad := range []map[string]any{{}, {"axis": "outside"}, {"axis": "Subjective"}} {
		c.fails(c.call("vocabulary.query", bad), circulation.ValueCodeInvalid, "invalid_axis")
	}
	c.fails(c.call("vocabulary.query", map[string]any{"axis": "subjective", "path": "tags..x"}), circulation.ValueCodeInvalid, "invalid_path")
	c.fails(c.call("vocabulary.query", map[string]any{"axis": "subjective", "path": "nowhere"}), circulation.ValueCodeNotFound, "path_not_found")
	c.fails(c.call("vocabulary.query", map[string]any{"axis": "subjective", "path": "tags.x"}), circulation.ValueCodeNotFound, "path_not_found")
	c.fails(c.call("vocabulary.query", map[string]any{"axis": "functional", "path": "tags"}), circulation.ValueCodeNotFound, "path_not_found")
}

//brique:covers vocabulary.patch | Manual additions are subject to the same semantic-path and compact-value filtering policy
//brique:covers vocabulary.patch | Short multiword semantic values are retained.
//brique:covers vocabulary.patch | The LLM vocabulary file is derived from the JSON vocabulary tree
//brique:covers vocabulary.patch | On success, vocabulary.patch returns updated_nodes, updated_values, and duration_ms.
//brique:covers vocabulary.patch | code invalid, reason missing_patch
//brique:covers vocabulary.patch | New values are additive; explicit value removals
func TestVocabularyPatchContract(t *testing.T) {
	c := vocabularyContract(t)
	c.ok(c.call("meaning.rebuild", map[string]any{}))
	for _, params := range []map[string]any{{}, {"patch": "x"}, {"patch": nil}} {
		c.fails(c.call("vocabulary.patch", params), circulation.ValueCodeInvalid, "missing_patch")
	}

	out := c.ok(c.call("vocabulary.patch", map[string]any{"patch": map[string]any{
		"outside_axis": map[string]any{"status": []any{"outside value"}},
		"functional": map[string]any{"manualcat": map[string]any{
			"styles": []any{"late night", vocabURL, vocabFilePath, vocabUUID, vocabHex, vocabLong, vocabMultiline},
		}},
	}}))
	for _, key := range []string{"updated_nodes", "updated_values", "duration_ms"} {
		if _, has := out[key]; !has {
			t.Fatalf("patch payload lacks %s: %v", key, out)
		}
	}
	if out["updated_values"] != float64(0) {
		t.Fatalf("updated_values is fixed to zero: %v", out)
	}
	jsonFile, llmFile := c.vocabularyFiles()
	assertVocabularyPolicy(t, "patched vocabulary.json", jsonFile)
	if strings.Contains(jsonFile, "outside") || !strings.Contains(jsonFile, "late night") {
		t.Fatalf("patched vocabulary.json: %s", jsonFile)
	}
	if !strings.Contains(llmFile, "manualcat") || strings.Contains(llmFile, "late night") {
		t.Fatalf("the llm map must follow the json tree without values: %s", llmFile)
	}
	styles := func() []any {
		got := c.ok(c.call("vocabulary.query", map[string]any{"axis": "functional", "path": "manualcat.styles"}))
		list, _ := got["vocabulary"].([]any)
		return list
	}

	// Additive: a second patch keeps the first values.
	c.ok(c.call("vocabulary.patch", map[string]any{"patch": map[string]any{
		"add": []any{map[string]any{"path": []any{"functional", "manualcat", "styles"}, "value": "sunrise set"}},
	}}))
	if got := styles(); !reflect.DeepEqual(got, []any{"late night", "sunrise set"}) {
		t.Fatalf("additive patch: %v", got)
	}
	// An explicit removal retracts one value, including an observed one.
	c.ok(c.call("vocabulary.patch", map[string]any{"patch": map[string]any{
		"remove": []any{
			map[string]any{"path": []any{"functional", "manualcat", "styles"}, "value": "late night"},
			map[string]any{"path": []any{"subjective", vocabPathMarker, "labels"}, "value": vocabKept},
		},
	}}))
	if got := styles(); !reflect.DeepEqual(got, []any{"sunrise set"}) {
		t.Fatalf("removal: %v", got)
	}
	if published, _ := c.vocabularyFiles(); strings.Contains(published, vocabKept) {
		t.Fatalf("the observed value was not retracted: %s", published)
	}
}

//brique:covers vocabulary.patch | code configuration, reason schema_create_failed or vocab_schema_failed
//brique:covers vocabulary.delete | code unavailable, reason db_open_failed or tx_begin_failed
func TestVocabularyPatchAndDeleteContractAnUnreadableProjectionIsUnavailable(t *testing.T) {
	c := vocabularyContract(t)
	c.put(projectionDirName+"/meaning.current", "meaning.1.sqlite")
	garbage := strings.Repeat("this is not a database ", 8)
	c.put(projectionDirName+"/meaning.1.sqlite", garbage)
	c.fails(c.call("vocabulary.patch", map[string]any{"patch": map[string]any{"functional": map[string]any{"a": []any{"b"}}}}),
		circulation.ValueCodeUnavailable, "db_open_failed")
	c.fails(c.call("vocabulary.delete", map[string]any{"path": "functional.a"}), circulation.ValueCodeUnavailable, "db_open_failed")
	if c.read(projectionDirName+"/meaning.1.sqlite") != garbage {
		t.Fatal("a failed call wrote into the projection")
	}
}

//brique:covers vocabulary.patch | code internal, reason vocab_patch_apply_failed
//brique:covers vocabulary.delete | code internal, reason write_failed
func TestVocabularyPatchAndDeleteContractCommitBeforeTheVocabularyFiles(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	c := vocabularyContract(t)
	c.ok(c.call("meaning.rebuild", map[string]any{}))
	projection := filepath.Join(c.root, projectionDirName)
	queryNames(c, map[string]any{"element_kind": "capacity"}) // the pooled connection holds the database open
	if err := os.Chmod(projection, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(projection, 0o755) })

	c.fails(c.call("vocabulary.patch", map[string]any{"patch": map[string]any{"functional": map[string]any{"pending": []any{"pending term"}}}}),
		circulation.ValueCodeInternal, "write_failed")
	c.fails(c.call("vocabulary.delete", map[string]any{"path": "subjective.tags"}), circulation.ValueCodeInternal, "write_failed")
	if err := os.Chmod(projection, 0o755); err != nil {
		t.Fatal(err)
	}
	published, _ := c.vocabularyFiles()
	if strings.Contains(published, "pending term") || !strings.Contains(published, `"tags"`) {
		t.Fatalf("the files were refreshed despite the failures: %s", published)
	}
	// Both commits survived: the next finalizing pass publishes them.
	c.ok(c.call("vocabulary.patch", map[string]any{"patch": map[string]any{}}))
	published, _ = c.vocabularyFiles()
	if !strings.Contains(published, "pending term") || strings.Contains(published, `"tags"`) {
		t.Fatalf("the next pass did not publish the committed changes: %s", published)
	}
}

//brique:covers vocabulary.delete | vocabulary.delete is root-only and targets a single resolved vocabulary path.
//brique:covers vocabulary.delete | Deletion removes the targeted node from the SQLite vocabulary projection
//brique:covers vocabulary.delete | The capability does not rebuild the full projection
//brique:covers vocabulary.delete | On success, vocabulary.delete returns the deleted_path and duration_ms.
//brique:covers vocabulary.delete | Successful deletion finalizes the provenance and merged vocabulary artifacts
//brique:covers vocabulary.delete | code invalid, reason missing_path
//brique:covers vocabulary.delete | code not_found, reason path_not_found
func TestVocabularyDeleteContract(t *testing.T) {
	c := vocabularyContract(t)
	c.ok(c.call("meaning.rebuild", map[string]any{}))
	c.ok(c.call("vocabulary.patch", map[string]any{"patch": map[string]any{
		"subjective": map[string]any{vocabPathMarker: map[string]any{"labels": []any{"manual term"}}},
	}}))
	for _, params := range []map[string]any{{}, {"path": " "}, {"path": 3}} {
		c.fails(c.call("vocabulary.delete", params), circulation.ValueCodeInvalid, "missing_path")
	}
	c.fails(c.call("vocabulary.delete", map[string]any{"path": "subjective.nowhere"}), circulation.ValueCodeNotFound, "path_not_found")
	c.fails(c.call("vocabulary.delete", map[string]any{"path": "/"}), circulation.ValueCodeNotFound, "path_not_found")

	// A descriptor added after the rebuild shows the deletion does not rebuild.
	c.put("capacity/late.json", `{"brique":{"cap_name":"late","kind":"dsl"},"objective":{"name":"late"},"subjective":{"latecomer":["seen late"]}}`)
	slash := "/subjective/" + vocabPathMarker + "/"
	out := c.ok(c.call("vocabulary.delete", map[string]any{"path": slash}))
	if out["deleted_path"] != strings.TrimSpace(slash) || out["duration_ms"] == nil {
		t.Fatalf("delete payload: %v", out)
	}
	published, llm := c.vocabularyFiles()
	if strings.Contains(published, vocabPathMarker) || strings.Contains(llm, vocabPathMarker) || strings.Contains(published, "manual term") {
		t.Fatalf("the deleted path is still published: %s\n%s", published, llm)
	}
	if strings.Contains(published, "latecomer") {
		t.Fatalf("the deletion rebuilt the projection: %s", published)
	}
	if !strings.Contains(published, `"tags"`) {
		t.Fatalf("the deletion went beyond its path: %s", published)
	}
	c.fails(c.call("vocabulary.query", map[string]any{"axis": "subjective", "path": vocabPathMarker}), circulation.ValueCodeNotFound, "path_not_found")
	c.fails(c.call("vocabulary.delete", map[string]any{"path": "subjective." + vocabPathMarker}), circulation.ValueCodeNotFound, "path_not_found")
	// The meaning rows are untouched.
	if got := queryNames(c, map[string]any{"element_kind": "capacity", "filters": []any{map[string]any{"path": "subjective.tags", "op": "EQ", "value": "x"}}}); len(got) != 2 {
		t.Fatalf("the deletion touched the meaning rows: %v", got)
	}
}

//brique:covers vocabulary.delete | code not_found, reason path_not_found
func TestVocabularyDeleteContractAProjectionFailureIsNotAMissingPath(t *testing.T) {
	c := vocabularyContract(t)
	c.ok(c.call("meaning.rebuild", map[string]any{}))
	db, err := sql.Open(sqliteDriverName, sqliteConnDSN(dbPath(c.root)))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`ALTER TABLE vocab_nodes RENAME TO vocab_nodes_moved`); err != nil {
		t.Fatal(err)
	}
	c.fails(c.call("vocabulary.delete", map[string]any{"path": "subjective.tags"}), circulation.ValueCodeUnavailable, "query_failed")
}
