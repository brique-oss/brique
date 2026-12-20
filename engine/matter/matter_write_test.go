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

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

func TestMatterWrite_N1_MWR_01_Helpers(t *testing.T) {
	if got := catalogSubstanceMode(CatalogEntry{}); got != "" {
		t.Fatalf("catalogSubstanceMode empty entry should be empty")
	}
	if got := catalogSubstanceMode(CatalogEntry{Brique: map[string]any{circulation.KeySubstanceMode: " BRIQUE "}}); got != circulation.ValueModeBrique {
		t.Fatalf("catalogSubstanceMode normalize mismatch: %q", got)
	}

	if _, err := readJSONMapFile("missing.json"); err == nil {
		t.Fatalf("readJSONMapFile should fail on missing file")
	}

	tmp := filepath.Join(t.TempDir(), "x.json")
	if err := os.WriteFile(tmp, []byte(`{"a":{"b":1},"arr":[{"x":1}]}`), 0o644); err != nil {
		t.Fatalf("write fixture json: %v", err)
	}
	m, err := readJSONMapFile(tmp)
	if err != nil || m["a"] == nil {
		t.Fatalf("readJSONMapFile parse mismatch err=%v map=%#v", err, m)
	}

	src := map[string]any{"a": map[string]any{"b": 1}, "arr": []any{map[string]any{"x": 1}}}
	cl := shared.DeepCloneMap(src)
	clA := cl["a"].(map[string]any)
	clA["b"] = 2
	if src["a"].(map[string]any)["b"] != 1 {
		t.Fatalf("deepCloneMap should not mutate source map")
	}

	dst := map[string]any{"a": map[string]any{"b": 1}, "k": "v"}
	mergeMapRecursive(dst, map[string]any{"a": map[string]any{"c": 2}, "k": "v2"})
	if dst["k"] != "v2" || dst["a"].(map[string]any)["c"] != 2 {
		t.Fatalf("mergeMapRecursive result mismatch: %#v", dst)
	}

	if got, ok := parsePositiveRevision("42"); !ok || got != 42 {
		t.Fatalf("parsePositiveRevision string mismatch: got=%d ok=%v", got, ok)
	}
	if _, ok := parsePositiveRevision(1.5); ok {
		t.Fatalf("parsePositiveRevision should reject fractional numbers")
	}
	if _, ok := parsePositiveRevision("not-a-revision"); ok {
		t.Fatalf("parsePositiveRevision should reject malformed strings")
	}
}

func TestApplySemanticPatch_CanonicalArrayPathAndTransaction(t *testing.T) {
	doc := map[string]any{
		circulation.KeyBrique: map[string]any{
			"engine_config": map[string]any{
				"interfaces": []any{map[string]any{"name": "llm"}},
				"execution":  map[string]any{"wrappers": []any{map[string]any{"run": map[string]any{"env_name": "old"}}}},
			},
		},
		circulation.KeyObjective: map[string]any{}, circulation.KeySubjective: map[string]any{}, circulation.KeyFunctional: map[string]any{},
	}
	patch := map[string]any{"operations": []any{
		map[string]any{"op": "set", "path": []any{circulation.KeyBrique, "engine_config", "interfaces", 0, "name"}, "value": "llm_llm"},
		map[string]any{"op": "set", "path": []any{circulation.KeyBrique, "engine_config", "execution", "wrappers", 0, "run", "env_name"}, "value": "prod"},
	}}
	if err := applySemanticPatch(doc, patch); err != nil {
		t.Fatalf("canonical semantic patch: %v", err)
	}
	config := doc[circulation.KeyBrique].(map[string]any)["engine_config"].(map[string]any)
	if got := config["interfaces"].([]any)[0].(map[string]any)["name"]; got != "llm_llm" {
		t.Fatalf("interface name = %#v", got)
	}
	if got := config["execution"].(map[string]any)["wrappers"].([]any)[0].(map[string]any)["run"].(map[string]any)["env_name"]; got != "prod" {
		t.Fatalf("wrapper env_name = %#v", got)
	}

	failed := map[string]any{"operations": []any{
		map[string]any{"op": "set", "path": []any{circulation.KeyBrique, "engine_config", "interfaces", 0, "name"}, "value": "must-not-stick"},
		map[string]any{"op": "set", "path": []any{circulation.KeyBrique, "engine_config", "interfaces", 9, "name"}, "value": "invalid"},
	}}
	if err := applySemanticPatch(doc, failed); err == nil {
		t.Fatal("out-of-bounds patch should fail")
	}
	if got := config["interfaces"].([]any)[0].(map[string]any)["name"]; got != "llm_llm" {
		t.Fatalf("failed patch mutated source: %#v", got)
	}
}

func TestMatterWrite_N1_MWR_02_CapMatterWriteGuards(t *testing.T) {
	l, commCh, ctxDir := newMatterLoopHarness(t)

	l.capMatterWrite(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-missing-id",
			Correlation: &circulation.Correlation{},
		},
	})
	m := recvMatterLoopMsg(t, commCh, "matter_write missing id")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeInvalid {
		t.Fatalf("missing matter_id should be invalid: %#v", m)
	}

	l.capMatterWrite(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-noop",
			Params:      map[string]any{circulation.KeyMatterID: "m1"},
			Correlation: &circulation.Correlation{},
		},
	})
	m = recvMatterLoopMsg(t, commCh, "matter_write noop")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeRefused || m.Response.Error.Details[circulation.KeyReason] != circulation.ValueReasonNoOpWrite {
		t.Fatalf("noop should be refused/no_op_write: %#v", m)
	}

	l.capMatterWrite(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-unknown",
			Params: map[string]any{
				circulation.KeyMatterID: "unknown",
				circulation.KeyMeaning:  map[string]any{"x": 1},
			},
			Correlation: &circulation.Correlation{},
		},
	})
	m = recvMatterLoopMsg(t, commCh, "matter_write unknown")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeRefused || m.Response.Error.Details[circulation.KeyReason] != circulation.ValueReasonMatterNotInCatalog {
		t.Fatalf("unknown matter should be refused/not_in_catalog: %#v", m)
	}

	l.catalogSetMatter("m-wrap", CatalogEntry{Brique: map[string]any{circulation.KeySubstanceMode: circulation.ValueModeWrapper}})
	l.capMatterWrite(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-wrap-data",
			Params: map[string]any{
				circulation.KeyMatterID: "m-wrap",
				circulation.KeyData:     "payload",
			},
			Correlation: &circulation.Correlation{},
		},
	})
	m = recvMatterLoopMsg(t, commCh, "matter_write payload in wrapper mode")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeRefused || m.Response.Error.Details[circulation.KeyReason] != circulation.ValueReasonDataNotWritableInMode {
		t.Fatalf("payload in wrapper mode should be refused: %#v", m)
	}

	if err := os.MkdirAll(filepath.Join(ctxDir, matterDirName), 0o755); err != nil {
		t.Fatalf("mkdir matter root: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ctxDir, matterDirName, "m2"+matterDescriptorSuffix), []byte(`{"brique":{"substance_mode":"brique"}}`), 0o644); err != nil {
		t.Fatalf("write m2 matter.json: %v", err)
	}
	l.catalogSetMatter("m2", CatalogEntry{Brique: map[string]any{circulation.KeySubstanceMode: circulation.ValueModeBrique}})

	l.capMatterWrite(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-invalid-patch",
			Params: map[string]any{
				circulation.KeyMatterID: "m2",
				circulation.KeyMeaning:  "bad",
			},
			Correlation: &circulation.Correlation{},
		},
	})
	m = recvMatterLoopMsg(t, commCh, "matter_write invalid patch")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeInvalid || m.Response.Error.Details[circulation.KeyReason] != circulation.ValueReasonInvalidPatch {
		t.Fatalf("invalid patch should be invalid/invalid_patch: %#v", m)
	}

	l.capMatterWrite(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-invalid-payload",
			Params: map[string]any{
				circulation.KeyMatterID: "m2",
				circulation.KeyData:     123,
			},
			Correlation: &circulation.Correlation{},
		},
	})
	m = recvMatterLoopMsg(t, commCh, "matter_write invalid payload")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeInvalid || m.Response.Error.Details[circulation.KeyReason] != circulation.ValueReasonInvalidPayload {
		t.Fatalf("invalid payload should be invalid/invalid_payload: %#v", m)
	}
}

func TestMatterWrite_N1_MWR_03_CapMatterWriteInlineSuccess(t *testing.T) {
	l, commCh, ctxDir := newMatterLoopHarness(t)
	mid := "m-ok"
	if err := os.MkdirAll(filepath.Join(ctxDir, matterDirName), 0o755); err != nil {
		t.Fatalf("mkdir matter root: %v", err)
	}
	initial := `{"objective":{"a":1,"tags":["keep","drop"]},"functional":{"f":1},"brique":{"substance_mode":"brique","revision":7}}`
	if err := os.WriteFile(filepath.Join(ctxDir, matterDirName, mid+matterDescriptorSuffix), []byte(initial), 0o644); err != nil {
		t.Fatalf("write initial matter.json: %v", err)
	}
	l.catalogSetMatter(mid, CatalogEntry{Brique: map[string]any{
		circulation.KeyKind:          circulation.ValueEntryKindMatter,
		circulation.KeySubstanceMode: circulation.ValueModeBrique,
		circulation.KeyRevision:      int64(7),
	}})

	l.capMatterWrite(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-write-ok",
			From:        circulation.Address{Context: "/ctx/caller"},
			To:          circulation.Address{Context: "/ctx/matter", Cap: "matter_write"},
			Params: map[string]any{
				circulation.KeyMatterID: mid,
				circulation.KeyMeaning:  map[string]any{circulation.KeyObjective: map[string]any{"a": 2}},
				circulation.KeySemanticPatch: map[string]any{
					"add": []any{
						map[string]any{circulation.KeyPath: []any{circulation.KeyObjective, "tags"}, circulation.KeyValue: "new"},
					},
					"remove": []any{
						map[string]any{circulation.KeyPath: []any{circulation.KeyObjective, "tags"}, circulation.KeyValue: "drop"},
					},
				},
				circulation.KeyData: "hello",
			},
			Correlation: &circulation.Correlation{RootIntentionID: "root-1"},
		},
	})
	m := recvMatterLoopMsg(t, commCh, "matter_write inline success")
	if m.Response.Status != circulation.ValueStatusOK || m.Response.Payload[circulation.KeyOK] != true {
		t.Fatalf("matter_write success response mismatch: %#v", m)
	}
	newRev, ok := m.Response.Payload[circulation.KeyRevision].(int64)
	if !ok || newRev <= 0 {
		t.Fatalf("expected positive int64 revision in response, got %#v", m.Response.Payload[circulation.KeyRevision])
	}

	b, err := os.ReadFile(filepath.Join(ctxDir, matterDirName, mid+"."+defaultSubstanceExt))
	if err != nil || string(b) != "hello" {
		t.Fatalf("payload should be committed to data.bin, err=%v payload=%q", err, string(b))
	}
	doc, err := readJSONMapFile(filepath.Join(ctxDir, matterDirName, mid+matterDescriptorSuffix))
	if err != nil {
		t.Fatalf("read committed matter.json: %v", err)
	}
	syn, _ := doc[circulation.KeyBrique].(map[string]any)
	if got := syn[circulation.KeyRevision]; got == nil {
		t.Fatalf("matter.json should contain brique.revision: %#v", doc)
	}
	obj := doc[circulation.KeyObjective].(map[string]any)
	tags := obj["tags"].([]any)
	if len(tags) != 2 || tags[0] != "keep" || tags[1] != "new" {
		t.Fatalf("semantic_patch should add/remove objective.tags: %#v", obj)
	}
}

func TestMatterWrite_N1_MWR_03d_ExpectedRevisionSerializesConcurrentWriters(t *testing.T) {
	l, commCh, ctxDir := newMatterLoopHarness(t)
	mid := "m-expected-revision"
	if err := os.MkdirAll(filepath.Join(ctxDir, matterDirName), 0o755); err != nil {
		t.Fatalf("mkdir matter root: %v", err)
	}

	// Keep the starting revision ahead of the wall clock and exactly
	// representable as float64 when matter.json is decoded into map[string]any.
	// This also proves the strict current+1 fallback.
	currentRev := (revNow() + int64(time.Hour) + 1023) / 1024 * 1024
	initial := fmt.Sprintf(`{"functional":{"winner":"none"},"brique":{"substance_mode":"wrapper","revision":%d}}`, currentRev)
	matterPath := filepath.Join(ctxDir, matterDirName, mid+matterDescriptorSuffix)
	if err := os.WriteFile(matterPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write initial matter.json: %v", err)
	}
	l.catalogSetMatter(mid, CatalogEntry{Brique: map[string]any{
		circulation.KeySubstanceMode: circulation.ValueModeWrapper,
		circulation.KeyRevision:      currentRev,
	}})

	// A stale guard is refused before the descriptor or revision changes.
	l.capMatterWrite(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-stale",
			Params: map[string]any{
				circulation.KeyMatterID:         mid,
				circulation.KeyExpectedRevision: currentRev - 1,
				circulation.KeyFunctional:       map[string]any{"winner": "stale"},
			},
			Correlation: &circulation.Correlation{},
		},
	})
	stale := recvMatterLoopMsg(t, commCh, "matter_write stale expected_revision")
	if stale.Response.Status != circulation.ValueStatusError || stale.Response.Error == nil ||
		stale.Response.Error.Code != circulation.ValueCodeRefused ||
		stale.Response.Error.Details[circulation.KeyReason] != circulation.ValueReasonRevisionMismatch ||
		shared.AnyToInt64(stale.Response.Error.Details[circulation.KeyCurrentRevision]) != currentRev {
		t.Fatalf("stale expected_revision response mismatch: %#v", stale)
	}

	type result struct {
		id    string
		label string
	}
	writers := []result{{id: "i-race-a", label: "a"}, {id: "i-race-b", label: "b"}}
	var wg sync.WaitGroup
	for _, writer := range writers {
		writer := writer
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.capMatterWrite(circulation.Message{
				Kind: circulation.ValueKindIntention,
				Intention: circulation.Intention{
					IntentionID: writer.id,
					Params: map[string]any{
						circulation.KeyMatterID:         mid,
						circulation.KeyExpectedRevision: currentRev,
						circulation.KeyFunctional:       map[string]any{"winner": writer.label},
					},
					Correlation: &circulation.Correlation{},
				},
			})
		}()
	}
	wg.Wait()

	responses := map[string]circulation.Response{}
	for range writers {
		msg := recvMatterLoopMsg(t, commCh, "matter_write expected_revision race")
		responses[msg.Response.IntentionID] = msg.Response
	}

	successes, refusals := 0, 0
	winnerID := ""
	winnerRev := int64(0)
	for _, writer := range writers {
		resp := responses[writer.id]
		switch resp.Status {
		case circulation.ValueStatusOK:
			successes++
			winnerID = writer.id
			winnerRev = shared.AnyToInt64(resp.Payload[circulation.KeyRevision])
		case circulation.ValueStatusError:
			if resp.Error == nil || resp.Error.Code != circulation.ValueCodeRefused || resp.Error.Details[circulation.KeyReason] != circulation.ValueReasonRevisionMismatch {
				t.Fatalf("writer %s unexpected refusal: %#v", writer.id, resp)
			}
			refusals++
		default:
			t.Fatalf("writer %s unexpected response: %#v", writer.id, resp)
		}
	}
	if successes != 1 || refusals != 1 {
		t.Fatalf("expected exactly one success and one refusal, got successes=%d refusals=%d", successes, refusals)
	}
	if winnerRev != currentRev+1 {
		t.Fatalf("strict revision progression mismatch: got %d want %d", winnerRev, currentRev+1)
	}

	var committed struct {
		Functional map[string]any `json:"functional"`
		Brique     struct {
			Revision int64 `json:"revision"`
		} `json:"brique"`
	}
	b, err := os.ReadFile(matterPath)
	if err != nil {
		t.Fatalf("read committed matter.json: %v", err)
	}
	if err := json.Unmarshal(b, &committed); err != nil {
		t.Fatalf("decode committed matter.json: %v", err)
	}
	wantLabel := "a"
	if winnerID == "i-race-b" {
		wantLabel = "b"
	}
	if committed.Brique.Revision != winnerRev || committed.Functional["winner"] != wantLabel {
		t.Fatalf("committed winner mismatch: winner=%s rev=%d doc=%#v", winnerID, winnerRev, committed)
	}
}

func TestMatterWrite_ExpectedRevisionExactJSONNumberAndDecimalString(t *testing.T) {
	l, commCh, ctxDir := newMatterLoopHarness(t)
	const currentRev int64 = 1791628249992121001
	const mid = "m-exact-json-revision"
	if err := os.MkdirAll(filepath.Join(ctxDir, matterDirName), 0o755); err != nil {
		t.Fatalf("mkdir matter root: %v", err)
	}
	descriptorPath := filepath.Join(ctxDir, matterDirName, mid+matterDescriptorSuffix)
	initial := fmt.Sprintf(`{"functional":{"winner":"none"},"brique":{"kind":"matter","substance_mode":"wrapper","revision":%d}}`, currentRev)
	if err := os.WriteFile(descriptorPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write matter descriptor: %v", err)
	}
	l.catalogSetMatter(mid, CatalogEntry{Brique: map[string]any{
		circulation.KeyKind:          circulation.ValueEntryKindMatter,
		circulation.KeySubstanceMode: circulation.ValueModeWrapper,
		circulation.KeyRevision:      currentRev,
	}})

	decodeWrite := func(id, revisionJSON, winner string) circulation.Message {
		t.Helper()
		raw := fmt.Sprintf(`{"kind":"intention","intention":{"intention_id":%q,"to":{"context":"/root","cap":"matter.write","type":"matter"},"from":{"context":"/root","cap":"test","type":"test"},"identity":{},"params":{"matter_id":%q,"expected_revision":%s,"functional":{"winner":%q}},"correlation":{}}}`, id, mid, revisionJSON, winner)
		var msg circulation.Message
		if err := json.Unmarshal([]byte(raw), &msg); err != nil {
			t.Fatalf("decode raw write %s: %v", id, err)
		}
		return msg
	}

	for _, stale := range []int64{currentRev - 1, currentRev + 1} {
		l.capMatterWrite(decodeWrite(fmt.Sprintf("stale-%d", stale), strconv.FormatInt(stale, 10), "must-not-commit"))
		resp := recvMatterLoopMsg(t, commCh, "exact numeric revision mismatch")
		if resp.Response.Error == nil || resp.Response.Error.Code != circulation.ValueCodeRefused ||
			resp.Response.Error.Details[circulation.KeyReason] != circulation.ValueReasonRevisionMismatch {
			t.Fatalf("stale exact numeric guard should be refused: %#v", resp)
		}
	}

	var unchanged struct {
		Functional map[string]any `json:"functional"`
		Brique     struct {
			Revision int64 `json:"revision"`
		} `json:"brique"`
	}
	before, err := os.ReadFile(descriptorPath)
	if err != nil || json.Unmarshal(before, &unchanged) != nil {
		t.Fatalf("read unchanged descriptor: %v", err)
	}
	if unchanged.Functional["winner"] != "none" || unchanged.Brique.Revision != currentRev {
		t.Fatalf("mismatched guards mutated descriptor: %#v", unchanged)
	}

	l.capMatterWrite(decodeWrite("exact-number", strconv.FormatInt(currentRev, 10), "number"))
	numberResp := recvMatterLoopMsg(t, commCh, "exact numeric revision success")
	if numberResp.Response.Status != circulation.ValueStatusOK {
		t.Fatalf("exact numeric guard should succeed: %#v", numberResp)
	}
	nextRev := shared.AnyToInt64(numberResp.Response.Payload[circulation.KeyRevision])
	if nextRev <= currentRev {
		t.Fatalf("revision did not progress: got %d want > %d", nextRev, currentRev)
	}
	wire, err := json.Marshal(numberResp)
	if err != nil || !bytes.Contains(wire, []byte(`"revision":`+strconv.FormatInt(nextRev, 10))) {
		t.Fatalf("response revision was not serialized as an exact JSON integer: %s err=%v", wire, err)
	}

	l.capMatterWrite(decodeWrite("exact-string", fmt.Sprintf("%q", strconv.FormatInt(nextRev, 10)), "string"))
	stringResp := recvMatterLoopMsg(t, commCh, "decimal string revision success")
	if stringResp.Response.Status != circulation.ValueStatusOK {
		t.Fatalf("decimal string guard should remain accepted: %#v", stringResp)
	}
}

func TestMatterWrite_N1_MWR_03b_CapMatterWriteSemanticPatchOnlyCommitsMatterJSON(t *testing.T) {
	l, commCh, ctxDir := newMatterLoopHarness(t)
	mid := "m-semantic-only"
	if err := os.MkdirAll(filepath.Join(ctxDir, matterDirName), 0o755); err != nil {
		t.Fatalf("mkdir matter root: %v", err)
	}
	initial := `{"objective":{"genre":{"secondary":["hard-bop","blues","modal"]}},"brique":{"substance_mode":"brique","revision":7}}`
	if err := os.WriteFile(filepath.Join(ctxDir, matterDirName, mid+matterDescriptorSuffix), []byte(initial), 0o644); err != nil {
		t.Fatalf("write initial matter.json: %v", err)
	}
	l.catalogSetMatter(mid, CatalogEntry{Brique: map[string]any{
		circulation.KeyKind:          circulation.ValueEntryKindMatter,
		circulation.KeySubstanceMode: circulation.ValueModeBrique,
		circulation.KeyRevision:      int64(7),
	}})

	l.capMatterWrite(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-write-semantic-only",
			From:        circulation.Address{Context: "/ctx/caller"},
			To:          circulation.Address{Context: "/ctx/matter", Cap: "matter_write"},
			Params: map[string]any{
				circulation.KeyMatterID: mid,
				circulation.KeySemanticPatch: map[string]any{
					"remove": []any{
						map[string]any{
							circulation.KeyPath:  []any{circulation.KeyObjective, "genre", "secondary"},
							circulation.KeyValue: "hard-bop",
						},
					},
				},
			},
			Correlation: &circulation.Correlation{RootIntentionID: "root-semantic-only"},
		},
	})
	m := recvMatterLoopMsg(t, commCh, "matter_write semantic_patch only")
	if m.Response.Status != circulation.ValueStatusOK || m.Response.Payload[circulation.KeyOK] != true {
		t.Fatalf("matter_write semantic_patch only response mismatch: %#v", m)
	}
	newRev, ok := m.Response.Payload[circulation.KeyRevision].(int64)
	if !ok || newRev <= 0 {
		t.Fatalf("semantic_patch only should return positive revision, got %#v", m.Response.Payload[circulation.KeyRevision])
	}

	doc, err := readJSONMapFile(filepath.Join(ctxDir, matterDirName, mid+matterDescriptorSuffix))
	if err != nil {
		t.Fatalf("read committed matter.json: %v", err)
	}
	obj := doc[circulation.KeyObjective].(map[string]any)
	genre := obj["genre"].(map[string]any)
	secondary := genre["secondary"].([]any)
	if len(secondary) != 2 || secondary[0] != "blues" || secondary[1] != "modal" {
		t.Fatalf("semantic_patch only should commit removed terminal value: %#v", secondary)
	}
	syn := doc[circulation.KeyBrique].(map[string]any)
	if got := shared.AnyToInt64(syn[circulation.KeyRevision]); got <= 7 {
		t.Fatalf("matter.json revision should be bumped, got %d", got)
	}
}

func TestMatterWrite_N1_MWR_03c_CapMatterWriteSemanticPatchRejectsUnrecognizedRootPath(t *testing.T) {
	l, commCh, ctxDir := newMatterLoopHarness(t)
	mid := "m-semantic-bad-root"
	if err := os.MkdirAll(filepath.Join(ctxDir, matterDirName), 0o755); err != nil {
		t.Fatalf("mkdir matter root: %v", err)
	}
	initial := `{"objective":{"a":1},"brique":{"substance_mode":"brique","revision":3}}`
	descriptorPath := filepath.Join(ctxDir, matterDirName, mid+matterDescriptorSuffix)
	if err := os.WriteFile(descriptorPath, []byte(initial), 0o644); err != nil {
		t.Fatalf("write initial matter.json: %v", err)
	}
	l.catalogSetMatter(mid, CatalogEntry{Brique: map[string]any{
		circulation.KeyKind:          circulation.ValueEntryKindMatter,
		circulation.KeySubstanceMode: circulation.ValueModeBrique,
		circulation.KeyRevision:      int64(3),
	}})

	l.capMatterWrite(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-write-semantic-bad-root",
			From:        circulation.Address{Context: "/ctx/caller"},
			To:          circulation.Address{Context: "/ctx/matter", Cap: "matter_write"},
			Params: map[string]any{
				circulation.KeyMatterID: mid,
				circulation.KeySemanticPatch: map[string]any{
					"add": []any{
						map[string]any{
							circulation.KeyPath:  []any{"tours"},
							circulation.KeyValue: []any{"t1"},
						},
					},
				},
			},
			Correlation: &circulation.Correlation{RootIntentionID: "root-semantic-bad-root"},
		},
	})
	m := recvMatterLoopMsg(t, commCh, "matter_write semantic_patch unrecognized root")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeInvalid || m.Response.Error.Details[circulation.KeyReason] != circulation.ValueReasonInvalidPatch {
		t.Fatalf("semantic_patch with unrecognized root path should be invalid/invalid_patch: %#v", m)
	}

	doc, err := readJSONMapFile(descriptorPath)
	if err != nil {
		t.Fatalf("read matter.json: %v", err)
	}
	if _, ok := doc["tours"]; ok {
		t.Fatalf("rejected semantic_patch must not leave a stray root key in matter.json: %#v", doc)
	}
	syn := doc[circulation.KeyBrique].(map[string]any)
	if got := shared.AnyToInt64(syn[circulation.KeyRevision]); got != 3 {
		t.Fatalf("rejected semantic_patch must not bump revision, got %d", got)
	}
}

//brique:covers matter.write | Each HTTP upload lease owns unique temporary payload and descriptor files
//brique:covers matter.write | A deferred upload fails with a revision conflict
func TestMatterWrite_N1_MWR_04_FinalizeWriteLeaseAfterUpload(t *testing.T) {
	l, _, ctxDir := newMatterLoopHarness(t)

	if _, _, err := l.finalizeWriteLeaseAfterUpload(nil, 0); err == nil {
		t.Fatalf("nil lease should fail")
	}

	mid := "m-finalize"
	mRoot := filepath.Join(ctxDir, matterDirName)
	if err := os.MkdirAll(mRoot, 0o755); err != nil {
		t.Fatalf("mkdir matter root: %v", err)
	}
	l.catalogSetMatter(mid, CatalogEntry{Brique: map[string]any{
		circulation.KeyKind:          circulation.ValueEntryKindMatter,
		circulation.KeySubstanceMode: circulation.ValueModeBrique,
		circulation.KeyRevision:      int64(7),
	}})

	tmpPayload := filepath.Join(mRoot, mid+".data"+tmpSuffix)
	finalPayload := filepath.Join(mRoot, mid+".data")
	if err := os.WriteFile(tmpPayload, []byte("payload-lease"), 0o644); err != nil {
		t.Fatalf("write tmp payload: %v", err)
	}
	// Flat layout: the pending matter.json tmp file MUST be prefixed by matterID,
	// since matterRoot is now shared across all matters (this is the critical fix
	// verified here: finalizeWriteLeaseAfterUpload must not collide across matters).
	tmpMatter := filepath.Join(mRoot, mid+matterDescriptorSuffix+tmpSuffix)
	updatedDoc := map[string]any{circulation.KeyBrique: map[string]any{
		circulation.KeyKind:          circulation.ValueEntryKindMatter,
		circulation.KeySubstanceMode: circulation.ValueModeBrique,
		circulation.KeyRevision:      int64(8),
	}}
	mb, _ := json.Marshal(updatedDoc)
	if err := os.WriteFile(tmpMatter, mb, 0o644); err != nil {
		t.Fatalf("write tmp matter.json: %v", err)
	}

	lzStale := &lease{
		mode:             leaseWrite,
		matter:           mid,
		rev:              int64(6),
		matterRoot:       mRoot,
		tmpSubstancePath: tmpPayload,
		tmpMatterPath:    tmpMatter,
		substancePath:    finalPayload,
		newBrique:        map[string]any{circulation.KeyRevision: int64(8)},
	}
	if _, _, err := l.finalizeWriteLeaseAfterUpload(lzStale, int64(len("payload-lease"))); err == nil {
		t.Fatalf("stale rev should fail finalize")
	}

	if err := os.WriteFile(tmpPayload, []byte("payload-lease"), 0o644); err != nil {
		t.Fatalf("rewrite tmp payload: %v", err)
	}
	if err := os.WriteFile(tmpMatter, mb, 0o644); err != nil {
		t.Fatalf("rewrite tmp matter.json: %v", err)
	}
	lz := &lease{
		mode:             leaseWrite,
		matter:           mid,
		rev:              int64(7),
		matterRoot:       mRoot,
		tmpSubstancePath: tmpPayload,
		tmpMatterPath:    tmpMatter,
		substancePath:    finalPayload,
		newBrique:        map[string]any{circulation.KeyRevision: int64(8), circulation.KeySubstanceMode: circulation.ValueModeBrique},
	}
	newRev, warn, err := l.finalizeWriteLeaseAfterUpload(lz, int64(len("payload-lease")))
	if err != nil || warn != "" || newRev != 8 {
		t.Fatalf("finalize success mismatch rev=%d warn=%q err=%v", newRev, warn, err)
	}
	if b, err := os.ReadFile(finalPayload); err != nil || string(b) != "payload-lease" {
		t.Fatalf("final payload should be committed, err=%v payload=%q", err, string(b))
	}
	if _, err := os.Stat(filepath.Join(mRoot, mid+matterDescriptorSuffix)); err != nil {
		t.Fatalf("final matter.json should exist after finalize: %v", err)
	}
	e, ok := l.catalogGetMatter(mid)
	if !ok || e.Brique[circulation.KeyRevision] != int64(8) {
		t.Fatalf("catalog should be updated to new rev, entry=%#v", e)
	}
}

func TestMatterWrite_N1_MWR_05_CapStructurePatch(t *testing.T) {
	l, commCh, ctxDir := newMatterLoopHarness(t)

	l.capStructurePatch(circulation.Message{
		Kind:      circulation.ValueKindIntention,
		Intention: circulation.Intention{IntentionID: "i-struct-missing"},
	})
	m := recvMatterLoopMsg(t, commCh, "structure_patch missing id")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeInvalid {
		t.Fatalf("missing structure_id should be invalid: %#v", m)
	}

	l.capStructurePatch(circulation.Message{
		Kind:      circulation.ValueKindIntention,
		Intention: circulation.Intention{IntentionID: "i-struct-unknown", Params: map[string]any{circulation.KeyStructureID: "s1"}},
	})
	m = recvMatterLoopMsg(t, commCh, "structure_patch unknown")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeRefused {
		t.Fatalf("unknown structure should be refused: %#v", m)
	}

	l.catalogSetStructure("s1", CatalogEntry{Brique: map[string]any{circulation.KeyKind: circulation.ValueEntryKindMatter}})
	l.capStructurePatch(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-struct-wrong-kind",
			Params: map[string]any{
				circulation.KeyStructureID: "s1",
				circulation.KeyPatches:     []any{map[string]any{"path": []any{"functional", "x"}, "value": 2}},
			},
		},
	})
	m = recvMatterLoopMsg(t, commCh, "structure_patch wrong kind")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeRefused || m.Response.Error.Details[circulation.KeyReason] != circulation.ValueReasonWrongKind {
		t.Fatalf("wrong kind should be refused/wrong_kind: %#v", m)
	}

	l.catalogSetStructure("s1", CatalogEntry{Brique: map[string]any{
		circulation.KeyKind:     circulation.ValueEntryKindStructure,
		circulation.KeyRevision: int64(1),
	}})
	if err := os.MkdirAll(filepath.Join(ctxDir, structureDirName), 0o755); err != nil {
		t.Fatalf("mkdir structure dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ctxDir, structureDirName, "s1.json"), []byte(`{"functional":{"x":1,"tags":["keep","drop"],"items":[{"name":"old"}]},"brique":{"kind":"structure","revision":1}}`), 0o644); err != nil {
		t.Fatalf("write structure fixture: %v", err)
	}

	l.capStructurePatch(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-struct-bad-patches",
			Params: map[string]any{
				circulation.KeyStructureID: "s1",
				circulation.KeyPatches:     "bad",
			},
		},
	})
	m = recvMatterLoopMsg(t, commCh, "structure_patch invalid patches")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeInvalid {
		t.Fatalf("invalid patches should be invalid: %#v", m)
	}

	l.capStructurePatch(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-struct-ok",
			Params: map[string]any{
				circulation.KeyStructureID: "s1",
				circulation.KeyExpRev:      int64(1),
				circulation.KeyPatches: []any{
					map[string]any{"path": []any{"functional", "x"}, "value": 2},
				},
				circulation.KeySemanticPatch: map[string]any{
					"operations": []any{
						map[string]any{"op": "add", circulation.KeyPath: []any{circulation.KeyFunctional, "tags"}, circulation.KeyValue: "new"},
						map[string]any{"op": "remove", circulation.KeyPath: []any{circulation.KeyFunctional, "tags"}, circulation.KeyValue: "drop"},
						map[string]any{"op": "set", circulation.KeyPath: []any{circulation.KeyFunctional, "items", 0, "name"}, circulation.KeyValue: "changed"},
					},
				},
			},
		},
	})
	m = recvMatterLoopMsg(t, commCh, "structure_patch success")
	if m.Response.Status != circulation.ValueStatusOK || m.Response.Payload[circulation.KeyOK] != true {
		t.Fatalf("structure_patch success mismatch: %#v", m)
	}

	doc, err := readJSONMapFile(filepath.Join(ctxDir, structureDirName, "s1.json"))
	if err != nil {
		t.Fatalf("read patched structure file: %v", err)
	}
	fn := doc[circulation.KeyFunctional].(map[string]any)
	if shared.AnyToInt64(fn["x"]) != 2 {
		t.Fatalf("structure patch should update functional.x to 2, got %#v", fn["x"])
	}
	tags := fn["tags"].([]any)
	if len(tags) != 2 || tags[0] != "keep" || tags[1] != "new" {
		t.Fatalf("structure semantic_patch should add/remove functional.tags: %#v", fn)
	}
	if got := fn["items"].([]any)[0].(map[string]any)["name"]; got != "changed" {
		t.Fatalf("structure semantic_patch should traverse array index: %#v", got)
	}
}

func TestStructurePatchRevisionGuardCanonicalAliasesAndValidation(t *testing.T) {
	l, commCh, ctxDir := newMatterLoopHarness(t)
	if err := os.MkdirAll(filepath.Join(ctxDir, structureDirName), 0o755); err != nil {
		t.Fatalf("mkdir structure dir: %v", err)
	}

	seed := func(sid string, revision int64) {
		t.Helper()
		doc := fmt.Sprintf(`{"functional":{"value":"seed"},"brique":{"kind":"structure","revision":%d}}`, revision)
		if err := os.WriteFile(filepath.Join(ctxDir, structureDirName, sid+".json"), []byte(doc), 0o644); err != nil {
			t.Fatalf("write %s: %v", sid, err)
		}
		l.catalogSetStructure(sid, CatalogEntry{Brique: map[string]any{
			circulation.KeyKind:     circulation.ValueEntryKindStructure,
			circulation.KeyRevision: revision,
		}})
	}
	patch := func(id, sid string, guards map[string]any, value string) circulation.Message {
		t.Helper()
		params := map[string]any{
			circulation.KeyStructureID: sid,
			circulation.KeyPatches: []any{
				map[string]any{"path": []any{circulation.KeyFunctional, "value"}, "value": value},
			},
		}
		for key, raw := range guards {
			params[key] = raw
		}
		l.capStructurePatch(circulation.Message{
			Kind: circulation.ValueKindIntention,
			Intention: circulation.Intention{
				IntentionID: id,
				Params:      params,
			},
		})
		return recvMatterLoopMsg(t, commCh, id)
	}

	aliases := []string{
		circulation.KeyExpectedRevision,
		circulation.KeyLegacyExpRev,
		circulation.KeyExpRev,
	}
	for index, key := range aliases {
		sid := fmt.Sprintf("s-guard-%d", index)
		revision := int64(1791628249992121001 + index*10)
		seed(sid, revision)

		success := patch("success-"+key, sid, map[string]any{key: json.Number(strconv.FormatInt(revision, 10))}, "committed")
		if success.Response.Status != circulation.ValueStatusOK {
			t.Fatalf("guard %q should succeed: %#v", key, success)
		}
		committedRev := shared.AnyToInt64(success.Response.Payload[circulation.KeyRevision])

		refused := patch("refused-"+key, sid, map[string]any{key: revision}, "must-not-commit")
		if refused.Response.Error == nil || refused.Response.Error.Code != circulation.ValueCodeRefused ||
			refused.Response.Error.Details[circulation.KeyReason] != circulation.ValueReasonRevisionMismatch ||
			shared.AnyToInt64(refused.Response.Error.Details[circulation.KeyExpectedRevision]) != revision ||
			shared.AnyToInt64(refused.Response.Error.Details[circulation.KeyCurrentRevision]) != committedRev {
			t.Fatalf("guard %q mismatch response: %#v", key, refused)
		}
	}

	invalidCases := []struct {
		name   string
		guards map[string]any
	}{
		{name: "fractional", guards: map[string]any{circulation.KeyExpectedRevision: json.Number("1.5")}},
		{name: "negative", guards: map[string]any{circulation.KeyExpectedRevision: int64(-1)}},
		{name: "conflicting_aliases", guards: map[string]any{
			circulation.KeyExpectedRevision: int64(10),
			circulation.KeyLegacyExpRev:     int64(11),
		}},
	}
	for index, tc := range invalidCases {
		sid := fmt.Sprintf("s-invalid-guard-%d", index)
		seed(sid, 10)
		resp := patch("invalid-"+tc.name, sid, tc.guards, "must-not-commit")
		if resp.Response.Error == nil || resp.Response.Error.Code != circulation.ValueCodeInvalid {
			t.Fatalf("%s guard should be invalid: %#v", tc.name, resp)
		}
		doc, err := readJSONMapFile(filepath.Join(ctxDir, structureDirName, sid+".json"))
		if err != nil || doc[circulation.KeyFunctional].(map[string]any)["value"] != "seed" {
			t.Fatalf("%s invalid guard mutated structure: doc=%#v err=%v", tc.name, doc, err)
		}
	}
}
