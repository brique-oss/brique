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

// Contract tests of trace.inspect (engine/reflexive/capacity/trace.inspect.json).

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"brique_engine/engine/circulation"
)

func traceInspectContract(t *testing.T, ctxID string) *reflexiveContract {
	c := newReflexiveContractAt(t, ctxID)
	_ = os.RemoveAll(filepath.Join(c.root, traceDirName))
	return c
}

func (c *reflexiveContract) writeTrace(base time.Time, lines ...map[string]any) {
	c.t.Helper()
	writeTraceSegment(c.t, filepath.Join(c.root, traceDirName), base, lines)
}

func traceLine(ts time.Time, intentionID, cap string) map[string]any {
	return map[string]any{
		circulation.KeyTS: ts.Format(time.RFC3339Nano), circulation.KeyContextId: "/root",
		circulation.KeyTraceKind: circulation.ValueTraceCommIngress, circulation.KeyFamily: circulation.ValueOriginCommunication,
		circulation.KeyMsgKind: circulation.ValueKindIntention, circulation.KeyIntentionId: intentionID, circulation.KeyCap: cap,
	}
}

//brique:covers trace.inspect | code invalid, reason invalid_mode
//brique:covers trace.inspect | code invalid, reason invalid_time_range
//brique:covers trace.inspect | code invalid, reason invalid_limit, invalid_offset, invalid_order_by or invalid_scope
//brique:covers trace.inspect | code invalid, reason statistics_capacity_missing
//brique:covers trace.inspect | When time_range is present, both from_ts_ns and to_ts_ns are required
//brique:covers trace.inspect | Statistics mode is Context-local and requires filters.cap
func TestTraceInspectContractRejectsMalformedRequests(t *testing.T) {
	now := time.Now().UnixNano()
	for _, ctxID := range []string{"/root", "/root/kid"} {
		c := traceInspectContract(t, ctxID)
		for reason, cases := range map[string][]map[string]any{
			"invalid_mode": {{"mode": "bad"}},
			"invalid_time_range": {
				{"time_range": map[string]any{"from_ts_ns": now}},
				{"time_range": map[string]any{"to_ts_ns": now}},
				{"time_range": map[string]any{"from_ts_ns": 0, "to_ts_ns": now}},
				{"time_range": "last hour"},
				{"time_range": []any{now, now}},
			},
			"invalid_limit":               {{"limit": 0}, {"limit": 501}, {"limit": "10"}, {"limit": true}},
			"invalid_offset":              {{"offset": -1}, {"offset": 1_000_001}, {"offset": "x"}},
			"invalid_order_by":            {{"order_by": "id desc"}},
			"invalid_scope":               {{"scope": "world"}, {"scope": "instance", "mode": "facets"}, {"scope": "instance", "mode": "statistics", "filters": map[string]any{"cap": "x"}}},
			"statistics_capacity_missing": {{"mode": "statistics"}, {"mode": "statistics", "filters": map[string]any{"cap": " "}}},
		} {
			for _, params := range cases {
				c.fails(c.call("trace.inspect", params), circulation.ValueCodeInvalid, reason)
			}
		}
		if ctxID != "/root" {
			c.fails(c.call("trace.inspect", map[string]any{"scope": "instance"}), circulation.ValueCodeInvalid, "invalid_scope")
		}
	}
}

//brique:covers trace.inspect | Exactly one of events, statistics or facets is populated
//brique:covers trace.inspect | An empty or absent trace folder is treated as a valid empty result
//brique:covers trace.inspect | On success, returns events, statistics or facets, together with duration_ms and diagnostics.
//brique:covers trace.inspect | window_applied is included when a time_range was resolved.
//brique:covers trace.inspect | When time_range is absent, all available local trace segments are scanned.
func TestTraceInspectContractAnswersOneModeAndAnEmptyTraceIsValid(t *testing.T) {
	c := traceInspectContract(t, "/root")
	populated := func(out map[string]any) []string {
		keys := []string{}
		for _, key := range []string{"events", "statistics", "facets"} {
			if _, has := out[key]; has {
				keys = append(keys, key)
			}
		}
		return keys
	}
	check := func(stage string) {
		for mode, want := range map[string]string{"": "events", "EVENTS": "events", "statistics": "statistics", "facets": "facets"} {
			params := map[string]any{"filters": map[string]any{"cap": "mailbox.send"}}
			if mode != "" {
				params["mode"] = mode
			}
			out := c.ok(c.call("trace.inspect", params))
			if got := populated(out); len(got) != 1 || got[0] != want {
				t.Fatalf("%s mode %q populates %v", stage, mode, got)
			}
			if out["duration_ms"] == nil || out["diagnostics"] == nil || out["window_applied"] != nil {
				t.Fatalf("%s mode %q: %v", stage, mode, out)
			}
			if stage == "empty" {
				switch want {
				case "events":
					if events, ok := out["events"].([]any); !ok || len(events) != 0 {
						t.Fatalf("empty events: %v", out["events"])
					}
				case "statistics":
					stats, _ := out["statistics"].(map[string]any)
					if stats == nil || stats["calls"] != float64(0) {
						t.Fatalf("empty statistics: %v", out["statistics"])
					}
				case "facets":
					facets, ok := out["facets"].(map[string]any)
					if !ok {
						t.Fatalf("empty facets must keep the object shape: %#v", out["facets"])
					}
					for _, key := range []string{"trace_kind", "family", "reason_code", "msg_kind", "principal", "cap"} {
						if list, ok := facets[key].([]any); !ok || len(list) != 0 {
							t.Fatalf("empty facets %s: %#v", key, facets)
						}
					}
				}
			}
		}
	}
	check("empty")

	base := time.Now().UTC().Add(-time.Hour)
	c.writeTrace(base, traceLine(base, "old", "mailbox.send"))
	c.writeTrace(base.Add(30*time.Minute), traceLine(base.Add(30*time.Minute), "new", "mailbox.send"))
	check("filled")
	all := c.ok(c.call("trace.inspect", map[string]any{"order_by": "ts_ns ASC"}))
	if events, _ := all["events"].([]any); len(events) != 2 {
		t.Fatalf("without time_range every segment is read: %v", all["events"])
	}
	from, to := base.Add(20*time.Minute).UnixNano(), base.Add(40*time.Minute).UnixNano()
	windowed := c.ok(c.call("trace.inspect", map[string]any{"time_range": map[string]any{"from_ts_ns": to, "to_ts_ns": from}}))
	applied, _ := windowed["window_applied"].(map[string]any)
	if applied == nil || applied["from_ts_ns"] != float64(from) || applied["to_ts_ns"] != float64(to) {
		t.Fatalf("reversed bounds are swapped and echoed: %v", windowed["window_applied"])
	}
	if events, _ := windowed["events"].([]any); len(events) != 1 || events[0].(map[string]any)["intention_id"] != "new" {
		t.Fatalf("windowed events: %v", windowed["events"])
	}
}

//brique:covers trace.inspect | Projection work is bounded by file count, total scanned bytes, line count and build duration
func TestTraceInspectContractABoundedReadIsReportedPartial(t *testing.T) {
	dir := t.TempDir()
	base := time.Now().UTC().Add(-time.Minute)
	writeTraceSegment(t, dir, base, []map[string]any{traceLine(base, "i1", "x")})
	events, diags, err := traceReadEventsFromFolders([]traceFolderSource{{Path: dir}}, false, 0, 0, nil, "ts_ns DESC", 10, 0, false, time.Now().Add(-time.Second))
	if err != nil || len(events) != 0 || diags["resource_truncated"] != true {
		t.Fatalf("a read past its deadline: %d events, %#v, %v", len(events), diags, err)
	}
	if maxTraceBuildDuration >= 10*time.Second || maxTraceInstanceDuration != maxTraceBuildDuration {
		t.Fatalf("the trace budget must stay below the 10 s a substrate caller waits: %v / %v", maxTraceBuildDuration, maxTraceInstanceDuration)
	}
}

//brique:covers trace.inspect | diagnostics never carries an engine filesystem path to an external caller
func TestTraceInspectContractAnExternalCallerNeverSeesTheTraceFolderPath(t *testing.T) {
	f := newScopeFixture(t)
	base := time.Now().UTC().Add(-2 * time.Second)
	writeTraceSegment(t, filepath.Join(f.root, traceDirName), base, []map[string]any{traceLine(base, "i1", "mailbox.send")})
	for _, params := range []map[string]any{
		{"mode": "events"},
		{"mode": "facets"},
		{"mode": "statistics", "filters": map[string]any{"cap": "mailbox.send"}},
	} {
		local := scopeMap(t, f.local("trace.inspect", params, f.loop.capTraceInspect).Payload)
		if folder, _ := local["diagnostics"].(map[string]any)["trace_folder"].(string); !filepath.IsAbs(folder) {
			t.Fatalf("a local caller keeps the absolute folder: %v", local["diagnostics"])
		}
		external := f.call("everything", "trace.inspect", params, f.loop.capTraceInspect)
		text, _ := json.Marshal(external.Payload)
		if external.Status != circulation.ValueStatusOK || strings.Contains(string(text), f.root) {
			t.Fatalf("%v: an engine path reached an external caller: %s", params, text)
		}
		if folder := scopeMap(t, external.Payload)["diagnostics"].(map[string]any)["trace_folder"]; folder != traceDirName {
			t.Fatalf("%v: trace_folder for an external caller = %v", params, folder)
		}
	}
}

//brique:covers trace.inspect | code internal, reason projection_failed or statistics_failed
func TestTraceInspectContractAnUnreadableTraceIsAnInternalFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	c := traceInspectContract(t, "/root")
	base := time.Now().UTC().Add(-time.Minute)
	c.writeTrace(base, traceLine(base, "i1", "mailbox.send"))
	folder := filepath.Join(c.root, traceDirName)
	if err := os.Chmod(folder, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(folder, 0o755) })
	c.fails(c.call("trace.inspect", map[string]any{"mode": "events"}), circulation.ValueCodeInternal, "projection_failed")
	c.fails(c.call("trace.inspect", map[string]any{"mode": "facets"}), circulation.ValueCodeInternal, "projection_failed")
	c.fails(c.call("trace.inspect", map[string]any{"mode": "statistics", "filters": map[string]any{"cap": "mailbox.send"}}), circulation.ValueCodeInternal, "statistics_failed")
}

//brique:covers trace.inspect | A page in 'ts_ns DESC' is read from the newest segment backwards
func TestTraceInspectContractADescendingPageReadsTheNewestSegmentsFirst(t *testing.T) {
	c := traceInspectContract(t, "/root")
	base := time.Now().UTC().Add(-time.Hour)
	for i, id := range []string{"first", "second", "third"} {
		at := base.Add(time.Duration(i) * 10 * time.Minute)
		c.writeTrace(at, traceLine(at, id, "mailbox.send"))
	}
	out := c.ok(c.call("trace.inspect", map[string]any{"limit": 1}))
	diags := out["diagnostics"].(map[string]any)
	events, _ := out["events"].([]any)
	if len(events) != 1 || events[0].(map[string]any)["intention_id"] != "third" {
		t.Fatalf("newest page: %v", events)
	}
	if diags["read_order"] != "newest_first" || diags["files_scanned"] != float64(1) || diags["events_matched"] != float64(1) {
		t.Fatalf("the newest page must stop after the newest segment: %v", diags)
	}
	flow := c.ok(c.call("trace.inspect", map[string]any{"filters": map[string]any{"root_intention_id": "first"}}))
	fd := flow["diagnostics"].(map[string]any)
	if fd["read_order"] != nil || fd["files_scanned"] != float64(3) {
		t.Fatalf("a root_intention_id filter is read in chronological order: %v", fd)
	}
}
