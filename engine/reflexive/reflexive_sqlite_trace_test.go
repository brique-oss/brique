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

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"brique_engine/engine/circulation"
)

func writeTraceSegment(t *testing.T, traceDir string, start time.Time, lines []map[string]any) string {
	t.Helper()
	if err := os.MkdirAll(traceDir, 0o755); err != nil {
		t.Fatalf("mkdir trace dir: %v", err)
	}
	name := traceSegPrefix + start.UTC().Format(traceSegLayout) + traceSegSuffix
	p := filepath.Join(traceDir, name)

	var b strings.Builder
	for _, ln := range lines {
		j, err := json.Marshal(ln)
		if err != nil {
			t.Fatalf("marshal trace line: %v", err)
		}
		b.Write(j)
		b.WriteByte('\n')
	}
	if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
		t.Fatalf("write trace segment: %v", err)
	}
	return p
}

func payloadJSONMap(t *testing.T, in map[string]any) map[string]any {
	t.Helper()
	b, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("payload marshal: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("payload unmarshal: %v", err)
	}
	return out
}

func TestTraceReadCapacityStatisticsCollapsesBoundariesAndMeasuresRange(t *testing.T) {
	traceDir := filepath.Join(t.TempDir(), traceDirName)
	base := time.Now().UTC().Add(-time.Minute)
	event := func(offset time.Duration, id, kind, status, errorCode, capacity string) map[string]any {
		return map[string]any{
			circulation.KeyTS:          base.Add(offset).Format(time.RFC3339Nano),
			circulation.KeyContextId:   "/root/workspace",
			circulation.KeyTraceKind:   circulation.ValueTraceCommIngress,
			circulation.KeyFamily:      circulation.ValueOriginCommunication,
			circulation.KeyIntentionId: id,
			circulation.KeyMsgKind:     kind,
			circulation.KeyCap:         capacity,
			circulation.KeyType:        circulation.ValueTypeMatter,
			circulation.KeyStatus:      status,
			circulation.KeyErrorCode:   errorCode,
		}
	}
	writeTraceSegment(t, traceDir, base, []map[string]any{
		event(0, "i-1", circulation.ValueKindIntention, "", "", "matter.read"),
		event(10*time.Millisecond, "i-1", circulation.ValueKindIntention, "", "", "matter.read"),
		event(50*time.Millisecond, "i-1", circulation.ValueKindResponse, circulation.ValueStatusRunning, "", "matter.read"),
		event(100*time.Millisecond, "i-1", circulation.ValueKindResponse, circulation.ValueStatusOK, "", "matter.read"),
		event(time.Second, "i-2", circulation.ValueKindIntention, "", "", "matter.read"),
		event(1400*time.Millisecond, "i-2", circulation.ValueKindResponse, circulation.ValueStatusError, "failed", "matter.read"),
		event(3*time.Second, "i-3", circulation.ValueKindIntention, "", "", "matter.read"),
		event(4*time.Second, "other", circulation.ValueKindIntention, "", "", "matter.write"),
	})

	statistics, diagnostics, err := traceReadCapacityStatistics(traceDir, true, base.UnixNano(), base.Add(5*time.Second).UnixNano(), map[string]any{
		circulation.KeyCap:  "matter.read",
		circulation.KeyType: circulation.ValueTypeMatter,
	})
	if err != nil {
		t.Fatalf("statistics: %v", err)
	}
	if statistics["calls"] != 3 || statistics["completed"] != 2 || statistics["successes"] != 1 || statistics["errors"] != 1 || statistics["unanswered"] != 1 {
		t.Fatalf("unexpected counters: %#v", statistics)
	}
	execution := statistics["execution_ms"].(map[string]any)
	if execution["average"] != 250.0 || execution["minimum"] != 100.0 || execution["maximum"] != 400.0 {
		t.Fatalf("unexpected execution summary: %#v", execution)
	}
	if statistics["recurrence_ms"] != 1500.0 {
		t.Fatalf("unexpected recurrence: %#v", statistics["recurrence_ms"])
	}
	if diagnostics["strategy"] != "direct_jsonl_statistics" {
		t.Fatalf("unexpected diagnostics: %#v", diagnostics)
	}

	one, _, err := traceReadCapacityStatistics(traceDir, false, 0, 0, map[string]any{
		circulation.KeyCap:         "matter.read",
		circulation.KeyType:        circulation.ValueTypeMatter,
		circulation.KeyIntentionId: "i-2",
	})
	if err != nil {
		t.Fatalf("single-intention statistics: %v", err)
	}
	if one["calls"] != 1 || one["completed"] != 1 {
		t.Fatalf("single-intention counters: %#v", one)
	}
	oneExecution := one["execution_ms"].(map[string]any)
	if oneExecution["average"] != 400.0 {
		t.Fatalf("single-intention execution: %#v", oneExecution)
	}
}

func TestReflexiveSQLiteTrace_N1_RST_01_Helpers(t *testing.T) {
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	line, _ := json.Marshal(map[string]any{
		circulation.KeyTS:                ts,
		circulation.KeyContextId:         "/ctx/a",
		circulation.KeyTraceKind:         circulation.ValueTraceFamilyEnter,
		circulation.KeyFamily:            circulation.ValueOriginReflexive,
		circulation.KeyIntentionId:       "i1",
		circulation.KeyRootIntentionId:   "r1",
		circulation.KeyParentIntentionId: "p1",
		circulation.KeyMsgKind:           circulation.ValueKindIntention,
		circulation.KeyIntention:         map[string]any{circulation.KeyIntentionID: "i1"},
	})
	_, tsNs, inJSON, _, ok := parseTraceLine(line, true)
	if !ok || tsNs <= 0 || !strings.Contains(inJSON, `"intention_id":"i1"`) {
		t.Fatalf("parseTraceLine valid mismatch ok=%v ts=%d in=%q", ok, tsNs, inJSON)
	}
	if _, _, _, _, ok := parseTraceLine([]byte("bad"), false); ok {
		t.Fatalf("parseTraceLine invalid json should fail")
	}

	var sb strings.Builder
	args := make([]any, 0, 8)
	appendTraceFilters(&sb, &args, map[string]any{
		circulation.KeyIntentionId: "i1",
		circulation.KeyFamily:      circulation.ValueOriginReflexive,
		circulation.KeyCap:         "BOX.S",
	})
	if !strings.Contains(sb.String(), "intention_id = ?") || !strings.Contains(sb.String(), "LOWER(cap) LIKE") || len(args) != 3 || args[2] != "%box.s%" {
		t.Fatalf("appendTraceFilters mismatch sql=%q args=%#v", sb.String(), args)
	}
	if !traceWireMatchesFilters(circulation.TraceWire{Capacity: "mailbox.send"}, map[string]any{circulation.KeyCap: "BOX.S"}, nil) {
		t.Fatalf("capacity filter should match a case-insensitive substring")
	}
	if traceWireMatchesFilters(circulation.TraceWire{Capacity: "mailbox.read"}, map[string]any{circulation.KeyCap: "BOX.S"}, nil) {
		t.Fatalf("capacity filter should reject a missing substring")
	}
	if got := traceCapacityLikePattern(`READ_%`); got != `%read\_\%%` {
		t.Fatalf("capacity LIKE escaping mismatch: %q", got)
	}

	if !isAllowedTraceOrderBy("ts_ns DESC") || isAllowedTraceOrderBy("id desc") {
		t.Fatalf("isAllowedTraceOrderBy mismatch")
	}
	if isSQLiteBusy(fmt.Errorf("database is locked")) || isSQLiteBusy(nil) {
		t.Fatalf("isSQLiteBusy read the words of an error")
	}
}

// A database held by another writer is known by its SQLite result code.
func TestReflexiveSQLiteTrace_ABusyDatabaseIsKnownByItsResultCode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "busy.sqlite")
	holder, err := sql.Open(traceSQLiteDriverName, path)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	holder.SetMaxOpenConns(1)
	if _, err := holder.Exec("CREATE TABLE t (x INTEGER)"); err != nil {
		t.Fatal(err)
	}
	tx, err := holder.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec("INSERT INTO t VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	other, err := sql.Open(traceSQLiteDriverName, path+"?_pragma=busy_timeout(0)")
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	_, err = other.Exec("INSERT INTO t VALUES (2)")
	if err == nil {
		t.Fatal("a second writer was not refused")
	}
	if !isSQLiteBusy(err) {
		t.Fatalf("a busy database was not recognised: %v", err)
	}
}

func TestReflexiveSQLiteTrace_N1_RST_02_CapTraceInspectValidation(t *testing.T) {
	l, commCh, ctxDir := newReflexiveReadHarness(t)
	traceDir := filepath.Join(ctxDir, traceDirName)
	now := time.Now().UTC()
	writeTraceSegment(t, traceDir, now, []map[string]any{
		{
			circulation.KeyTS:        now.Format(time.RFC3339Nano),
			circulation.KeyContextId: "/ctx/read-a",
			circulation.KeyTraceKind: circulation.ValueTraceFamilyEnter,
			circulation.KeyFamily:    circulation.ValueOriginReflexive,
		},
	})

	l.capTraceInspect(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-bad-limit",
			Params:      map[string]any{circulation.KeyLimit: 9999},
		},
	})
	m := recvReflexiveReadMsg(t, commCh, "trace.inspect invalid limit")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeInvalid {
		t.Fatalf("invalid limit should return invalid: %#v", m)
	}

	l.capTraceInspect(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-bad-mode",
			Params:      map[string]any{circulation.KeyMode: "bad"},
		},
	})
	m = recvReflexiveReadMsg(t, commCh, "trace.inspect invalid mode")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeInvalid {
		t.Fatalf("invalid mode should return invalid: %#v", m)
	}

	l.capTraceInspect(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-bad-window",
			Params: map[string]any{
				circulation.KeyTimeRange: map[string]any{circulation.KeyFromTsNs: now.UnixNano()},
			},
		},
	})
	m = recvReflexiveReadMsg(t, commCh, "trace.inspect invalid time_range")
	if m.Response.Error == nil || m.Response.Error.Code != circulation.ValueCodeInvalid {
		t.Fatalf("invalid time_range should return invalid: %#v", m)
	}

	l.capTraceInspect(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-deep-page",
			Params: map[string]any{
				circulation.KeyLimit:  500,
				circulation.KeyOffset: 150_000,
			},
		},
	})
	m = recvReflexiveReadMsg(t, commCh, "trace.inspect deep page")
	if m.Response.Status != circulation.ValueStatusOK {
		t.Fatalf("deep lazy-loading offset should be accepted: %#v", m)
	}
}

func TestReflexiveSQLiteTrace_N1_RST_03_CapTraceInspectEvents(t *testing.T) {
	l, commCh, ctxDir := newReflexiveReadHarness(t)
	traceDir := filepath.Join(ctxDir, traceDirName)
	base := time.Now().UTC().Add(-2 * time.Second)

	line1Ts := base.Add(100 * time.Millisecond)
	line2Ts := base.Add(200 * time.Millisecond)
	writeTraceSegment(t, traceDir, base, []map[string]any{
		{
			circulation.KeyTS:          line1Ts.Format(time.RFC3339Nano),
			circulation.KeyContextId:   "/ctx/read-a",
			circulation.KeyTraceKind:   circulation.ValueTraceFamilyEnter,
			circulation.KeyFamily:      circulation.ValueOriginReflexive,
			circulation.KeyIntentionId: "i1",
			circulation.KeyIntention:   map[string]any{circulation.KeyIntentionID: "i1"},
		},
		{
			circulation.KeyTS:          line2Ts.Format(time.RFC3339Nano),
			circulation.KeyContextId:   "/ctx/read-a",
			circulation.KeyTraceKind:   circulation.ValueTraceFamilyExit,
			circulation.KeyFamily:      circulation.ValueOriginMatter,
			circulation.KeyIntentionId: "i2",
		},
	})

	l.capTraceInspect(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-events",
			Params: map[string]any{
				circulation.KeyMode:            circulation.ValueModeEvents,
				circulation.KeyLimit:           10,
				circulation.KeyOffset:          0,
				circulation.KeyOrderBy:         "ts_ns ASC",
				circulation.KeyIncludePayloads: true,
				circulation.KeyFilters:         map[string]any{circulation.KeyFamily: circulation.ValueOriginReflexive},
				circulation.KeyTimeRange: map[string]any{
					circulation.KeyFromTsNs: line1Ts.UnixNano(),
					circulation.KeyToTsNs:   line2Ts.UnixNano(),
				},
			},
		},
	})
	m := recvReflexiveReadMsg(t, commCh, "trace.inspect events")
	if m.Response.Status != circulation.ValueStatusOK {
		t.Fatalf("trace.inspect events should return ok: %#v", m)
	}
	pm := payloadJSONMap(t, m.Response.Payload)
	evs, ok := pm[circulation.KeyEvents].([]any)
	if !ok || len(evs) != 1 {
		t.Fatalf("trace.inspect events expected one filtered event: %#v", pm[circulation.KeyEvents])
	}
	ev := evs[0].(map[string]any)
	if ev[circulation.KeyFamily] != circulation.ValueOriginReflexive || ev[circulation.KeyIntentionJSON] == nil {
		t.Fatalf("event payload mismatch: %#v", ev)
	}
	if pm[circulation.KeyDiagnostics] == nil {
		t.Fatalf("diagnostics should be present in payload")
	}
}

func TestReflexiveSQLiteTrace_RootFilterIncludesUnstampedResponses(t *testing.T) {
	l, commCh, ctxDir := newReflexiveReadHarness(t)
	traceDir := filepath.Join(ctxDir, traceDirName)
	base := time.Now().UTC().Add(-2 * time.Second)
	rootID := "root-flow"
	childID := "child-flow"

	writeTraceSegment(t, traceDir, base, []map[string]any{
		{
			circulation.KeyTS:              base.Add(100 * time.Millisecond).Format(time.RFC3339Nano),
			circulation.KeyContextId:       "/ctx/read-a",
			circulation.KeyTraceKind:       circulation.ValueTraceCommIngress,
			circulation.KeyFamily:          circulation.ValueOriginCommunication,
			circulation.KeyIntentionId:     childID,
			circulation.KeyRootIntentionId: rootID,
			circulation.KeyMsgKind:         circulation.ValueKindIntention,
		},
		{
			circulation.KeyTS:          base.Add(200 * time.Millisecond).Format(time.RFC3339Nano),
			circulation.KeyContextId:   "/ctx/read-a",
			circulation.KeyTraceKind:   circulation.ValueTraceCommEgress,
			circulation.KeyFamily:      circulation.ValueOriginCommunication,
			circulation.KeyIntentionId: childID,
			circulation.KeyMsgKind:     circulation.ValueKindResponse,
		},
	})

	l.capTraceInspect(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "inspect-root-flow",
			Params: map[string]any{
				circulation.KeyMode:    circulation.ValueModeEvents,
				circulation.KeyLimit:   10,
				circulation.KeyOrderBy: "ts_ns ASC",
				circulation.KeyFilters: map[string]any{circulation.KeyRootIntentionId: rootID},
			},
		},
	})

	m := recvReflexiveReadMsg(t, commCh, "trace.inspect root flow")
	if m.Response.Status != circulation.ValueStatusOK {
		t.Fatalf("trace.inspect root flow should return ok: %#v", m)
	}
	events, ok := payloadJSONMap(t, m.Response.Payload)[circulation.KeyEvents].([]any)
	if !ok || len(events) != 2 {
		t.Fatalf("root filter should include intention and unstamped response: %#v", events)
	}
	if got := events[1].(map[string]any)[circulation.KeyMsgKind]; got != circulation.ValueKindResponse {
		t.Fatalf("second root-flow event kind=%v, want response", got)
	}
}

//brique:covers trace.inspect | scope=context reads only the addressed Context
func TestTraceInspect_InstanceScopeReadsChildJSONLAndOrdersGlobally(t *testing.T) {
	l, commCh, rootDir := newReflexiveReadHarness(t)
	l.frame.CtxId = "/root"
	childDir := filepath.Join(rootDir, "child")
	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(childDir, ContextDescriptorFilename), []byte(`{"brique":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Add(-time.Second)
	writeTraceSegment(t, filepath.Join(rootDir, traceDirName), base, []map[string]any{
		{circulation.KeyTS: base.Add(100 * time.Millisecond).Format(time.RFC3339Nano), circulation.KeyContextId: "/root", circulation.KeyTraceKind: circulation.ValueTraceCommIngress, circulation.KeyIntentionId: "instance-search", circulation.KeyCap: "mailbox.send"},
	})
	writeTraceSegment(t, filepath.Join(childDir, traceDirName), base.Add(50*time.Millisecond), []map[string]any{
		{circulation.KeyTS: base.Add(200 * time.Millisecond).Format(time.RFC3339Nano), circulation.KeyContextId: "/root/child", circulation.KeyTraceKind: circulation.ValueTraceCommIngress, circulation.KeyIntentionId: "instance-search", circulation.KeyCap: "mailbox.send"},
	})

	l.capTraceInspect(circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: "inspect-instance",
		Params: map[string]any{
			circulation.KeyMode:    circulation.ValueModeEvents,
			circulation.KeyScope:   "instance",
			circulation.KeyLimit:   10,
			circulation.KeyOrderBy: "ts_ns DESC",
			circulation.KeyFilters: map[string]any{circulation.KeyIntentionId: "instance-search"},
		},
	}})
	m := recvReflexiveReadMsg(t, commCh, "trace.inspect instance scope")
	if m.Response.Status != circulation.ValueStatusOK {
		t.Fatalf("instance trace search should succeed: %#v", m)
	}
	events, ok := payloadJSONMap(t, m.Response.Payload)[circulation.KeyEvents].([]any)
	if !ok || len(events) != 2 {
		t.Fatalf("instance trace search events=%#v", events)
	}
	if got := events[0].(map[string]any)[circulation.KeyContextId]; got != "/root/child" {
		t.Fatalf("global ordering first context=%v, want /root/child", got)
	}
	if events[0].(map[string]any)[circulation.KeyEventId] == events[1].(map[string]any)[circulation.KeyEventId] {
		t.Fatalf("instance event ids must be unique across Contexts")
	}
}

func TestTraceReadEvents_LargeSegmentDescendingPagination(t *testing.T) {
	traceDir := t.TempDir()
	base := time.Now().UTC().Add(-time.Minute)
	const count = 30017
	lines := make([]map[string]any, 0, count)
	for i := 0; i < count; i++ {
		lines = append(lines, map[string]any{
			circulation.KeyTS:          base.Add(time.Duration(i) * time.Microsecond).Format(time.RFC3339Nano),
			circulation.KeyContextId:   "/ctx/volume",
			circulation.KeyTraceKind:   circulation.ValueTraceCommIngress,
			circulation.KeyFamily:      circulation.ValueOriginCommunication,
			circulation.KeyIntentionId: fmt.Sprintf("intent-%05d", i),
			circulation.KeyMsgKind:     circulation.ValueKindIntention,
		})
	}
	writeTraceSegment(t, traceDir, base, lines)

	started := time.Now()
	first, diagnostics, err := traceReadEvents(traceDir, false, 0, 0, nil, "ts_ns DESC", 500, 0, false)
	if err != nil {
		t.Fatalf("large direct read: %v", err)
	}
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Fatalf("large direct read took %s, expected below substrate timeout", elapsed)
	}
	if len(first) != 500 || diagnostics["strategy"] != "direct_jsonl" {
		t.Fatalf("large direct read mismatch len=%d diagnostics=%#v", len(first), diagnostics)
	}
	if got := first[0][circulation.KeyIntentionId]; got != "intent-30016" {
		t.Fatalf("newest event=%v, want intent-30016", got)
	}

	second, _, err := traceReadEvents(traceDir, false, 0, 0, nil, "ts_ns DESC", 500, 500, false)
	if err != nil {
		t.Fatalf("second direct page: %v", err)
	}
	if len(second) != 500 {
		t.Fatalf("second page len=%d, want 500", len(second))
	}
	if first[len(first)-1][circulation.KeyEventId] == second[0][circulation.KeyEventId] {
		t.Fatalf("stable event ids must not overlap adjacent pages")
	}
	if got := second[0][circulation.KeyIntentionId]; got != "intent-29516" {
		t.Fatalf("second page newest=%v, want intent-29516", got)
	}
}

func TestReflexiveSQLiteTrace_N1_RST_04_CapTraceInspectFacets(t *testing.T) {
	l, commCh, ctxDir := newReflexiveReadHarness(t)
	traceDir := filepath.Join(ctxDir, traceDirName)
	base := time.Now().UTC().Add(-2 * time.Second)

	writeTraceSegment(t, traceDir, base, []map[string]any{
		{
			circulation.KeyTS:        base.Add(100 * time.Millisecond).Format(time.RFC3339Nano),
			circulation.KeyContextId: "/ctx/read-a",
			circulation.KeyTraceKind: circulation.ValueTraceFamilyEnter,
			circulation.KeyFamily:    circulation.ValueOriginReflexive,
			circulation.KeyMsgKind:   circulation.ValueKindIntention,
			circulation.KeyCap:       "mailbox.send",
		},
		{
			circulation.KeyTS:         base.Add(200 * time.Millisecond).Format(time.RFC3339Nano),
			circulation.KeyContextId:  "/ctx/read-a",
			circulation.KeyTraceKind:  circulation.ValueTraceFamilyError,
			circulation.KeyFamily:     circulation.ValueOriginReflexive,
			circulation.KeyReasonCode: circulation.ValueCodeInvalid,
			circulation.KeyCap:        "matter.read",
		},
	})

	l.capTraceInspect(circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: "i-facets",
			Params: map[string]any{
				circulation.KeyMode:  circulation.ValueModeFacets,
				circulation.KeyLimit: 10,
				circulation.KeyFilters: map[string]any{
					circulation.KeyCap: "BOX.S",
				},
			},
		},
	})
	m := recvReflexiveReadMsg(t, commCh, "trace.inspect facets")
	if m.Response.Status != circulation.ValueStatusOK {
		t.Fatalf("trace.inspect facets should return ok: %#v", m)
	}
	pm := payloadJSONMap(t, m.Response.Payload)
	facets, ok := pm[circulation.KeyFacets].(map[string]any)
	if !ok || facets[circulation.KeyFamily] == nil || facets[circulation.KeyTraceKind] == nil {
		t.Fatalf("facets payload mismatch: %#v", pm[circulation.KeyFacets])
	}
}

func TestReflexiveSQLiteTrace_N1_RST_05_ListTraceSegments(t *testing.T) {
	root := t.TempDir()
	t0 := time.Now().UTC().Add(-3 * time.Minute)
	t1 := t0.Add(1 * time.Minute)
	writeTraceSegment(t, root, t1, []map[string]any{})
	writeTraceSegment(t, root, t0, []map[string]any{})
	if err := os.WriteFile(filepath.Join(root, "trace-bad.jsonl"), []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("write invalid trace file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "random.txt"), []byte("x"), 0o644); err != nil {
		t.Fatalf("write random file: %v", err)
	}

	segs, err := listTraceSegments(root)
	if err != nil {
		t.Fatalf("listTraceSegments error: %v", err)
	}
	if len(segs) != 2 {
		t.Fatalf("expected 2 valid segments, got %d", len(segs))
	}
	if !segs[0].StartUTC.Before(segs[1].StartUTC) {
		t.Fatalf("segments should be sorted by StartUTC")
	}
}

// An instance-wide read shares one budget across every Context's trace: once it is spent, the folders left are not
// read and the answer says it is partial, so a caller waiting a few seconds gets an answer rather than a timeout.
//
//brique:covers trace.inspect | scope=instance shares one duration budget
func TestTraceInstanceReadSharesOneBudget(t *testing.T) {
	sources := make([]traceFolderSource, 0, 3)
	base := time.Now().UTC().Add(-time.Minute)
	for _, context := range []string{"/root", "/root/a", "/root/b"} {
		dir := t.TempDir()
		writeTraceSegment(t, dir, base, []map[string]any{{
			circulation.KeyTS: base.Format(time.RFC3339Nano), circulation.KeyContextId: context,
			circulation.KeyTraceKind: circulation.ValueTraceCommIngress, circulation.KeyFamily: circulation.ValueOriginCommunication,
			circulation.KeyIntentionId: "intent" + context, circulation.KeyMsgKind: circulation.ValueKindIntention,
		}})
		sources = append(sources, traceFolderSource{ContextID: context, Path: dir})
	}
	events, diags, err := traceReadEventsFromFolders(sources, false, 0, 0, nil, "ts_ns ASC", 500, 0, false, time.Now().Add(time.Minute))
	if err != nil || len(events) != 3 || diags["resource_truncated"] != nil {
		t.Fatalf("complete read: %d events, %#v, %v", len(events), diags, err)
	}
	events, diags, err = traceReadEventsFromFolders(sources, false, 0, 0, nil, "ts_ns ASC", 500, 0, false, time.Now().Add(-time.Second))
	if err != nil || len(events) != 0 || diags["resource_truncated"] != true || diags["trace_folders_unscanned"] != 3 {
		t.Fatalf("spent budget: %d events, %#v, %v", len(events), diags, err)
	}
}
