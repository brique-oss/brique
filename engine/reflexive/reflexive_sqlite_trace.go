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

// reflexive/reflexive_sqlite_trace.go
//
// Trace Projection (context-scoped, non-authoritative).
//
// Capability implemented (NOT root-only):
//   - trace.inspect
//
// Design constraints:
//   - Projection is DERIVED (never authoritative).
//   - Trace logs remain source of truth (JSONL segments in context-local trace/).
//   - Build a TEMP SQLite DB per request (no persistence contract).
//   - Windowing:
//       * if params.time_range is provided => only ingest events in [from,to]
//         and we pre-filter segments by filename timestamp via dichotomy.
//       * if params.time_range is absent => default is ALL files (scan all segments).
//   - Monotonicity intra-file is assumed (so we can stop reading a file once ts > to).
//   - Heavy payloads (intention/response) are stored only if present in the trace line,
//     and only returned if include_payloads=true.
//
// NOTE:
//   - This file is intentionally self-contained, “read-style”, similar to reflexive_sqlite.go.
//   - It uses circulation.Key* / circulation.Value* constants for JSON keys/values.
//     Ensure the missing keys/values are declared in circulation as requested.

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

const (
	traceSQLiteDriverName = "sqlite" // modernc

	traceDirName = "trace"

	// segment filename emitted by trace loop:
	// fmt.Sprintf("trace-%s.jsonl", time.Now().UTC().Format("20060102T150405.000Z0700"))
	traceSegPrefix = "trace-"
	traceSegSuffix = ".jsonl"
	traceSegLayout = "20060102T150405.000Z0700" // must match TraceLoop writer

	// safety clamps
	maxTraceInspectLimit  = 500
	maxTraceInspectOffset = 1_000_000 // bounded by the maximum scanned trace lines
	maxTraceFilesScanned  = 4096
	maxTraceLineBytes     = 8 * 1024 * 1024 // scanner buffer cap
	maxTraceBytesScanned  = 256 * 1024 * 1024
	maxTraceLinesScanned  = 1_000_000
	maxTraceBuildDuration = 5 * time.Second
	// An instance-wide read shares one budget across every Context's trace, shorter than the time a caller such as
	// the editor waits (5 s): it answers with what it read and says so, rather than letting the caller give up.
	maxTraceInstanceDuration = 3500 * time.Millisecond
)

// capTraceInspect
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/trace.inspect.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *ReflexiveLoop) capTraceInspect(msg circulation.Message) {
	in := msg.Intention
	start := time.Now()

	// Resolve trace root for THIS context (context-scoped, not root-only).
	traceFolder := ""
	if l.frame != nil && strings.TrimSpace(l.frame.ContextDir) != "" {
		traceFolder = filepath.Join(l.frame.ContextDir, traceDirName)
	}
	if traceFolder == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeUnavailable,
			map[string]any{circulation.KeyReason: "trace_folder_missing"},
			"trace folder unavailable",
		))
		return
	}

	// Params defaults
	limit := 50
	offset := 0
	orderBy := "ts_ns DESC"
	mode := circulation.ValueModeEvents
	includePayloads := false
	scope := "context"

	// time_range (optional). If missing => default ALL files (no window).
	var (
		hasWindow bool
		fromNs    int64
		toNs      int64
	)

	// filters (optional)
	filters := map[string]any(nil)

	if in.Params != nil {
		if v, ok := shared.AnyToInt(in.Params[circulation.KeyLimit]); ok {
			limit = v
		}
		if v, ok := shared.AnyToInt(in.Params[circulation.KeyOffset]); ok {
			offset = v
		}
		if s, ok := in.Params[circulation.KeyOrderBy].(string); ok && strings.TrimSpace(s) != "" {
			orderBy = strings.TrimSpace(s)
		}
		if s, ok := in.Params[circulation.KeyMode].(string); ok && strings.TrimSpace(s) != "" {
			mode = strings.TrimSpace(strings.ToLower(s))
		}
		if b, ok := in.Params[circulation.KeyIncludePayloads].(bool); ok {
			includePayloads = b
		}
		if s, ok := in.Params[circulation.KeyScope].(string); ok && strings.TrimSpace(s) != "" {
			scope = strings.ToLower(strings.TrimSpace(s))
		}
		if m, ok := in.Params[circulation.KeyFilters].(map[string]any); ok && m != nil {
			filters = m
		}

		// time_range:
		// params.time_range = { from_ts_ns, to_ts_ns }
		// (keys must be circulation.KeyTimeRange, KeyFromTsNs, KeyToTsNs)
		if tr, ok := in.Params[circulation.KeyTimeRange].(map[string]any); ok && tr != nil {
			if val, ok := tr[circulation.KeyFromTsNs]; ok {
				fv := shared.AnyToInt64(val)
				fromNs = fv
				hasWindow = true
			}
			if val, ok := tr[circulation.KeyToTsNs]; ok {
				tv := shared.AnyToInt64(val)
				toNs = tv
				hasWindow = true
			}
			// If one bound missing, treat as invalid (v1 strict).
			if hasWindow && (fromNs == 0 || toNs == 0) {
				l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
					map[string]any{circulation.KeyReason: "invalid_time_range"},
					"time_range requires from_ts_ns and to_ts_ns",
				))
				return
			}
			if hasWindow && fromNs > toNs {
				// swap
				fromNs, toNs = toNs, fromNs
			}
		}
	}

	// Validate bounds
	if limit <= 0 || limit > maxTraceInspectLimit {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: "invalid_limit"},
			"invalid limit",
		))
		return
	}
	if offset < 0 || offset > maxTraceInspectOffset {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: "invalid_offset"},
			"invalid offset",
		))
		return
	}
	if !isAllowedTraceOrderBy(orderBy) {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: "invalid_order_by"},
			"order_by must be one of: ts_ns ASC | ts_ns DESC",
		))
		return
	}
	// Normalize after validation so SQL sees only a canonical form.
	orderBy = strings.ToUpper(strings.TrimSpace(orderBy))

	if mode != circulation.ValueModeEvents && mode != circulation.ValueModeFacets && mode != circulation.ValueModeStatistics {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: "invalid_mode"},
			"mode must be one of: events|facets|statistics",
		))
		return
	}
	if scope != "context" && scope != "instance" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: "invalid_scope"},
			"scope must be one of: context|instance",
		))
		return
	}
	if mode == circulation.ValueModeStatistics && traceFilterString(filters, circulation.KeyCap) == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: "statistics_capacity_missing"},
			"statistics mode requires filters.cap",
		))
		return
	}
	if scope == "instance" && (mode != circulation.ValueModeEvents || l.frame == nil || l.frame.CtxId != shared.RootContextID) {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: "invalid_scope"},
			"instance scope is available in events mode on the root Context",
		))
		return
	}
	if mode == circulation.ValueModeStatistics {
		statistics, diags, err := traceReadCapacityStatistics(traceFolder, hasWindow, fromNs, toNs, filters)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				statistics = emptyTraceCapacityStatistics(traceFilterString(filters, circulation.KeyCap), traceFilterString(filters, circulation.KeyType))
				diags = map[string]any{"trace_folder": traceFolder, "strategy": "direct_jsonl_statistics"}
			} else {
				l.emitResponseError(errorResp(in, circulation.ValueCodeInternal,
					map[string]any{circulation.KeyReason: "statistics_failed"}, err.Error()))
				return
			}
		}
		payload := map[string]any{
			circulation.KeyStatistics:  statistics,
			circulation.KeyDurationMs:  time.Since(start).Milliseconds(),
			circulation.KeyDiagnostics: diags,
		}
		if hasWindow {
			payload[circulation.KeyWindowApplied] = map[string]any{
				circulation.KeyFromTsNs: fromNs,
				circulation.KeyToTsNs:   toNs,
			}
		}
		l.emitResponseOK(in, payload)
		return
	}

	// Message content is a separate right (trace/events/payloads, model §9.2): an
	// external caller without it neither receives the content fields nor can ask
	// for them, whatever the request says.
	withholdContent := false
	if scope := l.externalReadScope(in); scope != nil && !scope.CanTracePayloads(l.frame.CtxId) {
		if includePayloads {
			l.emitResponseError(errorResp(in, circulation.ValueCodeUnauthorized,
				map[string]any{circulation.KeyReason: "payloads_not_authorized"},
				"message content is not authorized",
			))
			return
		}
		withholdContent = true
	}

	// Event listing is the interactive path used by Trace Explorer. Reading the
	// JSONL source directly avoids rebuilding a temporary SQLite database for
	// every refresh (which is prohibitively slow on busy contexts).
	if mode == circulation.ValueModeEvents {
		var events []map[string]any
		var diags map[string]any
		var err error
		if scope == "instance" {
			events, diags, err = traceReadEventsFromFolders(traceInstanceFolders(l.frame.ContextDir), hasWindow, fromNs, toNs, filters, orderBy, limit, offset, includePayloads, time.Now().Add(maxTraceInstanceDuration))
		} else {
			events, diags, err = traceReadEvents(traceFolder, hasWindow, fromNs, toNs, filters, orderBy, limit, offset, includePayloads)
		}
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				events = []map[string]any{}
				diags = map[string]any{"trace_folder": traceFolder, "strategy": "direct_jsonl"}
			} else {
				l.emitResponseError(errorResp(in, circulation.ValueCodeInternal,
					map[string]any{circulation.KeyReason: "projection_failed"},
					err.Error(),
				))
				return
			}
		}
		if withholdContent {
			stripTraceContent(events)
		}
		payload := map[string]any{
			circulation.KeyEvents:      events,
			circulation.KeyDurationMs:  time.Since(start).Milliseconds(),
			circulation.KeyDiagnostics: diags,
		}
		if hasWindow {
			payload[circulation.KeyWindowApplied] = map[string]any{
				circulation.KeyFromTsNs: fromNs,
				circulation.KeyToTsNs:   toNs,
			}
		}
		l.emitResponseOK(in, payload)
		return
	}

	// Facet aggregation still uses the temporary projection.
	db, cleanup, diags, err := buildTraceTempDB(traceFolder, hasWindow, fromNs, toNs, includePayloads)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// No trace folder yet — empty projection is a valid result, not an error.
			emptyPayload := map[string]any{
				circulation.KeyDurationMs:  time.Since(start).Milliseconds(),
				circulation.KeyDiagnostics: map[string]any{"trace_folder": traceFolder},
			}
			if mode == circulation.ValueModeFacets {
				emptyPayload[circulation.KeyFacets] = []any{}
			} else {
				emptyPayload[circulation.KeyEvents] = []any{}
			}
			l.emitResponseOK(in, emptyPayload)
			return
		}
		l.emitResponseError(errorResp(in, circulation.ValueCodeInternal,
			map[string]any{circulation.KeyReason: "projection_failed"},
			err.Error(),
		))
		return
	}
	defer cleanup()

	// Query
	switch mode {
	case circulation.ValueModeFacets:
		facets, err := traceQueryFacets(db, hasWindow, fromNs, toNs, filters)
		if err != nil {
			code := circulation.ValueCodeInternal
			if isSQLiteBusy(err) {
				code = circulation.ValueCodeUnavailable
			} else {
				code = circulation.ValueCodeInvalid
			}
			l.emitResponseError(errorResp(in, code,
				map[string]any{circulation.KeyReason: "query_failed"},
				err.Error(),
			))
			return
		}
		payload := map[string]any{
			circulation.KeyFacets:     facets,
			circulation.KeyDurationMs: time.Since(start).Milliseconds(),
		}
		if hasWindow {
			payload[circulation.KeyWindowApplied] = map[string]any{
				circulation.KeyFromTsNs: fromNs,
				circulation.KeyToTsNs:   toNs,
			}
		}
		// optional diagnostics (nice for debugging; remove if you want)
		payload[circulation.KeyDiagnostics] = diags
		l.emitResponseOK(in, payload)
		return

	}
}

// parseTraceLine
//
// Functional role (Brique DSL):
// - >sequence:
//   - trim the JSONL line
//   - decode the line into raw trace fields
//   - extract normalized trace wire fields
//   - parse the RFC3339 timestamp to nanoseconds
//   - optionally extract raw intention and response payload JSON strings
//   - return parsed trace data and parse success flag
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
// - line []byte, includePayloads bool.
//
// Outputs:
// - returns (tw circulation.TraceWire, tsNs int64, intentionJSON, responseJSON string, ok bool).
//
// Contract:
// - Returns exactly one `(TraceWire, int64, string, string, bool)` tuple.
// - Emits no response, trace, or outbound message.
// - Returns `ok=false` for empty, malformed, or timestamp-invalid trace lines.

func parseTraceLine(line []byte, includePayloads bool) (tw circulation.TraceWire, tsNs int64, intentionJSON, responseJSON string, ok bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return tw, 0, "", "", false
	}

	var m map[string]json.RawMessage
	if err := shared.DecodeJSONUseNumber(line, &m); err != nil {
		return tw, 0, "", "", false
	}

	// Required-ish
	_ = json.Unmarshal(m[circulation.KeyTS], &tw.Timestamp)
	_ = json.Unmarshal(m[circulation.KeyContextId], &tw.ContextID)
	_ = json.Unmarshal(m[circulation.KeyTraceKind], &tw.TraceKind)
	_ = json.Unmarshal(m[circulation.KeyFamily], &tw.Family)
	// Optional
	_ = json.Unmarshal(m[circulation.KeyIntentionId], &tw.IntentionId)
	_ = json.Unmarshal(m[circulation.KeyMsgKind], &tw.MsgKind)
	_ = json.Unmarshal(m[circulation.KeyFromContext], &tw.FromContext)
	_ = json.Unmarshal(m[circulation.KeyToContext], &tw.ToContext)
	_ = json.Unmarshal(m[circulation.KeyCap], &tw.Capacity)
	_ = json.Unmarshal(m[circulation.KeyType], &tw.MessageType)
	_ = json.Unmarshal(m[circulation.KeyStatus], &tw.ResponseStatus)
	_ = json.Unmarshal(m[circulation.KeyErrorCode], &tw.ErrorCode)
	_ = json.Unmarshal(m[circulation.KeyParentIntentionId], &tw.ParentIntentionId)
	_ = json.Unmarshal(m[circulation.KeyRootIntentionId], &tw.RootIntentionId)
	_ = json.Unmarshal(m[circulation.KeyPrincipal], &tw.Principal)
	_ = json.Unmarshal(m[circulation.KeyActor], &tw.Actor)
	_ = json.Unmarshal(m[circulation.KeyReasonCode], &tw.ReasonCode)
	_ = json.Unmarshal(m[circulation.KeyUserText], &tw.UserText)
	_ = json.Unmarshal(m[circulation.KeyMessageTruncated], &tw.MessageTruncated)
	_ = json.Unmarshal(m[circulation.KeyMessageBytes], &tw.MessageBytes)
	_ = json.Unmarshal(m[circulation.KeyMessageSHA256], &tw.MessageSHA256)
	_ = json.Unmarshal(m[circulation.KeyPayloadKeys], &tw.PayloadKeys)

	if strings.TrimSpace(tw.Timestamp) == "" {
		return tw, 0, "", "", false
	}

	ts, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(tw.Timestamp))
	if err != nil {
		return tw, 0, "", "", false
	}
	tsNs = ts.UnixNano()

	if includePayloads {
		if raw, ok := m[circulation.KeyIntention]; ok && len(raw) > 0 && string(raw) != "null" {
			intentionJSON = string(raw)
		}
		if raw, ok := m[circulation.KeyResponse]; ok && len(raw) > 0 && string(raw) != "null" {
			responseJSON = string(raw)
		}
	}

	return tw, tsNs, intentionJSON, responseJSON, true
}

// traceReadEvents reads the authoritative JSONL segments without materializing
// a temporary database. It is intentionally bounded by the same resource caps
// as the projection builder. DESC queries retain only offset+limit matching
// rows, so the common latest-events request has bounded memory use.
func traceReadEvents(traceFolder string, hasWindow bool, fromNs, toNs int64, filters map[string]any, orderBy string, limit, offset int, includePayloads bool) ([]map[string]any, map[string]any, error) {
	return traceReadEventsFromFolders([]traceFolderSource{{Path: traceFolder}}, hasWindow, fromNs, toNs, filters, orderBy, limit, offset, includePayloads, time.Now().Add(maxTraceBuildDuration))
}

type traceFolderSource struct {
	ContextID string
	Path      string
}

func traceInstanceFolders(rootDir string) []traceFolderSource {
	const maxContexts = 5000
	out := make([]traceFolderSource, 0, 32)
	var visit func(string, string, int)
	visit = func(dir, contextID string, depth int) {
		if len(out) >= maxContexts || depth > maxReadStructureDepth {
			return
		}
		out = append(out, traceFolderSource{ContextID: contextID, Path: filepath.Join(dir, traceDirName)})
		for _, child := range childContextDirs(dir) {
			visit(filepath.Join(dir, child), strings.TrimSuffix(contextID, "/")+"/"+child, depth+1)
		}
	}
	visit(rootDir, shared.RootContextID, 0)
	return out
}

func traceReadEventsFromFolders(sources []traceFolderSource, hasWindow bool, fromNs, toNs int64, filters map[string]any, orderBy string, limit, offset int, includePayloads bool, deadline time.Time) ([]map[string]any, map[string]any, error) {
	if len(sources) > 1 {
		return traceReadEventsAcrossFolders(sources, hasWindow, fromNs, toNs, filters, orderBy, limit, offset, includePayloads, deadline)
	}
	diags := map[string]any{"strategy": "direct_jsonl", "trace_folders": len(sources)}
	if len(sources) == 1 {
		diags["trace_folder"] = sources[0].Path
	}
	segs := make([]traceSegment, 0)
	foldersFound := 0
	for _, source := range sources {
		st, err := os.Stat(source.Path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, diags, fmt.Errorf("trace folder stat failed: %w", err)
		}
		if !st.IsDir() {
			continue
		}
		foldersFound++
		folderSegments, err := listTraceSegments(source.Path)
		if err != nil {
			return nil, diags, err
		}
		for i := range folderSegments {
			if source.ContextID != "" {
				folderSegments[i].ID = strings.TrimPrefix(source.ContextID, "/") + ":" + folderSegments[i].ID
			}
		}
		segs = append(segs, folderSegments...)
	}
	if foldersFound == 0 {
		return nil, diags, fmt.Errorf("trace folder stat failed: %w", os.ErrNotExist)
	}
	sort.SliceStable(segs, func(i, j int) bool { return segs[i].StartUTC.Before(segs[j].StartUTC) })
	diags["trace_folders_found"] = foldersFound
	diags["segments_total"] = len(segs)
	segs, segmentsTruncated := selectTraceSegments(segs, hasWindow, fromNs, toNs)
	if segmentsTruncated {
		diags["segments_truncated"] = true
	}
	diags["segments_selected"] = len(segs)

	rootIDs := map[string]struct{}(nil)
	if root := traceFilterString(filters, circulation.KeyRootIntentionId); root != "" {
		rootIDs = map[string]struct{}{root: {}}
	}

	keep := limit + offset
	matches := make([]map[string]any, 0, minInt(keep, maxTraceInspectLimit))
	ringStart := 0
	matched := 0
	ascending := strings.HasSuffix(strings.ToUpper(strings.TrimSpace(orderBy)), "ASC")
	resourceTruncated, scanDiags, err := scanTraceSegments(segs, hasWindow, fromNs, toNs, includePayloads, deadline, func(segment string, lineNo int, tw circulation.TraceWire, tsNs int64, intentionJSON, responseJSON string) bool {
		if root := traceFilterString(filters, circulation.KeyRootIntentionId); root != "" && strings.TrimSpace(tw.IntentionId) != "" && (tw.IntentionId == root || tw.RootIntentionId == root) {
			rootIDs[tw.IntentionId] = struct{}{}
		}
		if !traceWireMatchesFilters(tw, filters, rootIDs) {
			return true
		}
		matched++
		if ascending {
			if matched <= offset {
				return true
			}
			matches = append(matches, traceWireEvent(segment, lineNo, tw, tsNs, intentionJSON, responseJSON, includePayloads))
			return len(matches) < limit
		}

		m := traceWireEvent(segment, lineNo, tw, tsNs, intentionJSON, responseJSON, includePayloads)
		if len(matches) < keep {
			matches = append(matches, m)
		} else if keep > 0 {
			matches[ringStart] = m
			ringStart = (ringStart + 1) % keep
		}
		return true
	})
	if err != nil {
		return nil, diags, err
	}
	diags["files_scanned"] = scanDiags.files
	diags["lines_scanned"] = scanDiags.lines
	diags["bytes_scanned"] = scanDiags.bytes
	diags["parse_errors"] = scanDiags.parseErrors
	diags["events_matched"] = matched
	if resourceTruncated {
		diags["resource_truncated"] = true
	}

	if !ascending {
		if ringStart > 0 {
			chronological := make([]map[string]any, 0, len(matches))
			chronological = append(chronological, matches[ringStart:]...)
			chronological = append(chronological, matches[:ringStart]...)
			matches = chronological
		}
		for i, j := 0, len(matches)-1; i < j; i, j = i+1, j-1 {
			matches[i], matches[j] = matches[j], matches[i]
		}
		start := offset
		if start > len(matches) {
			start = len(matches)
		}
		end := start + limit
		if end > len(matches) {
			end = len(matches)
		}
		matches = matches[start:end]
	}
	return matches, diags, nil
}

type traceCapacityCall struct {
	startNs   int64
	endNs     int64
	status    string
	errorCode string
}

// traceReadCapacityStatistics computes one compact capacity summary directly
// from authoritative JSONL. Repeated boundary events are collapsed by
// intention_id before call, duration, outcome and recurrence measurements.
func traceReadCapacityStatistics(traceFolder string, hasWindow bool, fromNs, toNs int64, filters map[string]any) (map[string]any, map[string]any, error) {
	capacity := traceFilterString(filters, circulation.KeyCap)
	messageType := traceFilterString(filters, circulation.KeyType)
	intentionID := traceFilterString(filters, circulation.KeyIntentionId)
	if capacity == "" {
		return nil, nil, fmt.Errorf("statistics requires filters.cap")
	}
	st, err := os.Stat(traceFolder)
	if err != nil {
		return nil, nil, fmt.Errorf("trace folder stat failed: %w", err)
	}
	if !st.IsDir() {
		return nil, nil, fmt.Errorf("trace folder stat failed: %w", os.ErrNotExist)
	}
	segs, err := listTraceSegments(traceFolder)
	if err != nil {
		return nil, nil, err
	}
	segmentsTotal := len(segs)
	segs, segmentsTruncated := selectTraceSegments(segs, hasWindow, fromNs, toNs)
	diags := map[string]any{
		"strategy":          "direct_jsonl_statistics",
		"trace_folder":      traceFolder,
		"segments_total":    segmentsTotal,
		"segments_selected": len(segs),
	}
	if segmentsTruncated {
		diags["segments_truncated"] = true
	}

	calls := make(map[string]*traceCapacityCall)
	resourceTruncated, scanDiags, err := scanTraceSegments(segs, hasWindow, fromNs, toNs, false, time.Now().Add(maxTraceBuildDuration), func(_ string, _ int, tw circulation.TraceWire, tsNs int64, _, _ string) bool {
		if !strings.EqualFold(strings.TrimSpace(tw.Capacity), capacity) || strings.TrimSpace(tw.IntentionId) == "" {
			return true
		}
		if intentionID != "" && strings.TrimSpace(tw.IntentionId) != intentionID {
			return true
		}
		if messageType != "" && !strings.EqualFold(strings.TrimSpace(tw.MessageType), messageType) {
			return true
		}
		call := calls[tw.IntentionId]
		if call == nil {
			call = &traceCapacityCall{}
			calls[tw.IntentionId] = call
		}
		switch strings.ToLower(strings.TrimSpace(tw.MsgKind)) {
		case circulation.ValueKindIntention:
			if call.startNs == 0 || tsNs < call.startNs {
				call.startNs = tsNs
			}
		case circulation.ValueKindResponse:
			if strings.EqualFold(strings.TrimSpace(tw.ResponseStatus), circulation.ValueStatusRunning) {
				return true
			}
			if call.endNs == 0 || tsNs > call.endNs {
				call.endNs = tsNs
				call.status = strings.TrimSpace(tw.ResponseStatus)
				call.errorCode = strings.TrimSpace(tw.ErrorCode)
			}
		}
		return true
	})
	if err != nil {
		return nil, diags, err
	}
	diags["files_scanned"] = scanDiags.files
	diags["lines_scanned"] = scanDiags.lines
	diags["bytes_scanned"] = scanDiags.bytes
	diags["parse_errors"] = scanDiags.parseErrors
	if resourceTruncated {
		diags["resource_truncated"] = true
	}

	starts := make([]int64, 0, len(calls))
	durations := make([]float64, 0, len(calls))
	successes := 0
	errorsCount := 0
	completed := 0
	for _, call := range calls {
		if call.startNs == 0 {
			continue
		}
		starts = append(starts, call.startNs)
		if call.endNs < call.startNs {
			continue
		}
		completed++
		durations = append(durations, float64(call.endNs-call.startNs)/float64(time.Millisecond))
		if call.errorCode != "" || strings.EqualFold(call.status, circulation.ValueStatusError) {
			errorsCount++
		} else if strings.EqualFold(call.status, circulation.ValueStatusOK) {
			successes++
		}
	}
	sort.Slice(starts, func(i, j int) bool { return starts[i] < starts[j] })
	result := emptyTraceCapacityStatistics(capacity, messageType)
	result["calls"] = len(starts)
	result["completed"] = completed
	result["successes"] = successes
	result["errors"] = errorsCount
	result["unanswered"] = len(starts) - completed
	if len(durations) > 0 {
		minimum, maximum, total := durations[0], durations[0], 0.0
		for _, duration := range durations {
			total += duration
			if duration < minimum {
				minimum = duration
			}
			if duration > maximum {
				maximum = duration
			}
		}
		result["execution_ms"] = map[string]any{"average": total / float64(len(durations)), "minimum": minimum, "maximum": maximum}
	}
	if len(starts) > 1 {
		var totalGap int64
		for i := 1; i < len(starts); i++ {
			totalGap += starts[i] - starts[i-1]
		}
		result["recurrence_ms"] = float64(totalGap) / float64(len(starts)-1) / float64(time.Millisecond)
	}
	return result, diags, nil
}

func emptyTraceCapacityStatistics(capacity, messageType string) map[string]any {
	return map[string]any{
		"capacity":   capacity,
		"type":       messageType,
		"calls":      0,
		"completed":  0,
		"successes":  0,
		"errors":     0,
		"unanswered": 0,
	}
}

func traceReadEventsAcrossFolders(sources []traceFolderSource, hasWindow bool, fromNs, toNs int64, filters map[string]any, orderBy string, limit, offset int, includePayloads bool, deadline time.Time) ([]map[string]any, map[string]any, error) {
	diags := map[string]any{"strategy": "direct_jsonl_instance", "trace_folders": len(sources)}
	needed := offset + limit
	combined := make([]map[string]any, 0, needed)
	foldersFound := 0
	unscanned := 0
	for _, source := range sources {
		if time.Now().After(deadline) {
			unscanned++
			continue
		}
		events, folderDiags, err := traceReadEventsFromFolders([]traceFolderSource{source}, hasWindow, fromNs, toNs, filters, orderBy, needed, 0, includePayloads, deadline)
		if truncated, _ := folderDiags["resource_truncated"].(bool); truncated {
			diags["resource_truncated"] = true
		}
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, diags, err
		}
		foldersFound++
		combined = append(combined, events...)
	}
	if foldersFound == 0 && unscanned == 0 {
		return nil, diags, fmt.Errorf("trace folder stat failed: %w", os.ErrNotExist)
	}
	ascending := strings.HasSuffix(strings.ToUpper(strings.TrimSpace(orderBy)), "ASC")
	sort.SliceStable(combined, func(i, j int) bool {
		left := shared.AnyToInt64(combined[i][circulation.KeyTsNs])
		right := shared.AnyToInt64(combined[j][circulation.KeyTsNs])
		if ascending {
			return left < right
		}
		return left > right
	})
	start := offset
	if start > len(combined) {
		start = len(combined)
	}
	end := start + limit
	if end > len(combined) {
		end = len(combined)
	}
	diags["trace_folders_found"] = foldersFound
	diags["events_matched_page_candidates"] = len(combined)
	if unscanned > 0 {
		diags["resource_truncated"] = true
		diags["trace_folders_unscanned"] = unscanned
	}
	return combined[start:end], diags, nil
}

type traceScanDiagnostics struct {
	files       int
	lines       int
	bytes       int64
	parseErrors int
}

// scanTraceSegments scans chronologically. The callback may return false once
// enough rows have been collected (notably for ascending pagination).
func scanTraceSegments(segs []traceSegment, hasWindow bool, fromNs, toNs int64, includePayloads bool, deadline time.Time, visit func(string, int, circulation.TraceWire, int64, string, string) bool) (bool, traceScanDiagnostics, error) {
	var d traceScanDiagnostics
	for _, seg := range segs {
		f, err := os.Open(seg.Path)
		if err != nil {
			continue
		}
		d.files++
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 256*1024), maxTraceLineBytes)
		lineNo := 0
		stopAll := false
		for sc.Scan() {
			lineNo++
			d.lines++
			line := sc.Bytes()
			d.bytes += int64(len(line)) + 1
			if d.lines > maxTraceLinesScanned || d.bytes > maxTraceBytesScanned || time.Now().After(deadline) {
				stopAll = true
				break
			}
			tw, tsNs, intentionJSON, responseJSON, ok := parseTraceLine(line, includePayloads)
			if !ok {
				d.parseErrors++
				continue
			}
			if hasWindow && tsNs < fromNs {
				continue
			}
			if hasWindow && tsNs > toNs {
				break
			}
			segmentID := seg.ID
			if segmentID == "" {
				segmentID = filepath.Base(seg.Path)
			}
			if !visit(segmentID, lineNo, tw, tsNs, intentionJSON, responseJSON) {
				_ = f.Close()
				return false, d, nil
			}
		}
		if err := sc.Err(); err != nil {
			_ = f.Close()
			return false, d, err
		}
		_ = f.Close()
		if stopAll {
			return true, d, nil
		}
	}
	return false, d, nil
}

func selectTraceSegments(segs []traceSegment, hasWindow bool, fromNs, toNs int64) ([]traceSegment, bool) {
	startIdx, endIdx := 0, len(segs)
	if hasWindow && len(segs) > 0 {
		fromT := time.Unix(0, fromNs).UTC()
		i := sort.Search(len(segs), func(i int) bool { return !segs[i].StartUTC.Before(fromT) })
		if i > 0 {
			startIdx = i - 1
		}
		toT := time.Unix(0, toNs).UTC()
		endIdx = sort.Search(len(segs), func(i int) bool { return segs[i].StartUTC.After(toT) })
		if endIdx < startIdx {
			endIdx = startIdx
		}
	}
	var truncated bool
	startIdx, endIdx, truncated = clampSegmentRange(startIdx, endIdx, hasWindow, maxTraceFilesScanned)
	return segs[startIdx:endIdx], truncated
}

func traceFilterString(filters map[string]any, key string) string {
	if filters == nil {
		return ""
	}
	s, _ := filters[key].(string)
	return strings.TrimSpace(s)
}

func traceWireMatchesFilters(tw circulation.TraceWire, filters map[string]any, rootIDs map[string]struct{}) bool {
	checks := []struct{ key, value string }{
		{circulation.KeyIntentionId, tw.IntentionId},
		{circulation.KeyParentIntentionId, tw.ParentIntentionId},
		{circulation.KeyPrincipal, tw.Principal},
		{circulation.KeyFamily, tw.Family},
		{circulation.KeyTraceKind, tw.TraceKind},
		{circulation.KeyReasonCode, tw.ReasonCode},
		{circulation.KeyMsgKind, tw.MsgKind},
	}
	for _, check := range checks {
		if wanted := traceFilterString(filters, check.key); wanted != "" && check.value != wanted {
			return false
		}
	}
	if wanted := traceFilterString(filters, circulation.KeyCap); wanted != "" && !strings.Contains(strings.ToLower(tw.Capacity), strings.ToLower(wanted)) {
		return false
	}
	if traceFilterString(filters, circulation.KeyRootIntentionId) != "" {
		_, ok := rootIDs[tw.IntentionId]
		return ok
	}
	return true
}

func traceWireEvent(segment string, lineNo int, tw circulation.TraceWire, tsNs int64, intentionJSON, responseJSON string, includePayloads bool) map[string]any {
	m := map[string]any{
		circulation.KeyEventId:   fmt.Sprintf("%s:%d", segment, lineNo),
		circulation.KeyTsNs:      tsNs,
		circulation.KeyTsRFC3339: tw.Timestamp,
		circulation.KeyContextId: tw.ContextID,
		circulation.KeyFamily:    tw.Family,
		circulation.KeyTraceKind: tw.TraceKind,
	}
	optional := []struct{ key, value string }{
		{circulation.KeyMsgKind, tw.MsgKind}, {circulation.KeyFromContext, tw.FromContext},
		{circulation.KeyToContext, tw.ToContext}, {circulation.KeyCap, tw.Capacity},
		{circulation.KeyType, tw.MessageType}, {circulation.KeyStatus, tw.ResponseStatus},
		{circulation.KeyErrorCode, tw.ErrorCode}, {circulation.KeyIntentionId, tw.IntentionId},
		{circulation.KeyRootIntentionId, tw.RootIntentionId}, {circulation.KeyParentIntentionId, tw.ParentIntentionId},
		{circulation.KeyPrincipal, tw.Principal}, {circulation.KeyActor, tw.Actor},
		{circulation.KeyReasonCode, tw.ReasonCode}, {circulation.KeyUserText, tw.UserText},
	}
	for _, field := range optional {
		if strings.TrimSpace(field.value) != "" {
			m[field.key] = field.value
		}
	}
	if tw.MessageTruncated {
		m[circulation.KeyMessageTruncated] = true
		m[circulation.KeyMessageBytes] = tw.MessageBytes
		if tw.MessageSHA256 != "" {
			m[circulation.KeyMessageSHA256] = tw.MessageSHA256
		}
		if len(tw.PayloadKeys) > 0 {
			m[circulation.KeyPayloadKeys] = append([]string(nil), tw.PayloadKeys...)
		}
	}
	if includePayloads {
		if strings.TrimSpace(intentionJSON) != "" {
			m[circulation.KeyIntentionJSON] = intentionJSON
		}
		if strings.TrimSpace(responseJSON) != "" {
			m[circulation.KeyResponseJSON] = responseJSON
		}
	}
	return m
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// -----------------------------
// Temp DB build (scan JSONL -> insert window rows)
// -----------------------------

type traceSegment struct {
	Path     string
	ID       string
	StartUTC time.Time
}

// buildTraceTempDB
//
// Functional role (Brique DSL):
// - >sequence:
//   - validate trace folder
//   - list candidate trace JSONL segments
//   - select segment window from filename timestamps when requested
//   - create temporary SQLite projection database and schema
//   - scan selected trace lines, apply time-window filtering, parse events, and insert projected rows
//   - return DB handle, cleanup callback, and ingest diagnostics
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - reads JSONL trace files from `traceFolder`.
// - creates and later removes a temporary SQLite database file under `traceFolder`.
// - inserts projected rows into the temporary SQLite database.
//
// Inputs:
// - traceFolder string, hasWindow bool, fromNs, toNs int64, includePayloads bool.
//
//
// Outputs:
// - returns (*sql.DB, func(), map[string]any, error).
//
//
// Contract:
// - Returns exactly one `(*sql.DB, func(), map[string]any, error)` tuple.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func buildTraceTempDB(traceFolder string, hasWindow bool, fromNs, toNs int64, includePayloads bool) (*sql.DB, func(), map[string]any, error) {
	diags := map[string]any{
		"trace_folder": traceFolder,
	}

	st, err := os.Stat(traceFolder)
	if err != nil {
		// Preserve os.IsNotExist semantics for caller (capTraceInspect).
		return nil, func() {}, diags, fmt.Errorf("trace folder stat failed: %w", err)
	}
	if !st.IsDir() {
		return nil, func() {}, diags, fmt.Errorf("trace folder is not a directory")
	}

	// List + parse segments
	segs, err := listTraceSegments(traceFolder)
	if err != nil {
		return nil, func() {}, diags, err
	}
	diags["segments_total"] = len(segs)

	// Select segment range
	startIdx := 0
	endIdx := len(segs)

	if hasWindow && len(segs) > 0 {
		fromT := time.Unix(0, fromNs).UTC()

		// lower_bound for first seg with StartUTC >= fromT
		i := sort.Search(len(segs), func(i int) bool {
			return !segs[i].StartUTC.Before(fromT)
		})
		if i > 0 {
			startIdx = i - 1 // take previous segment to avoid missing window events
		} else {
			startIdx = 0
		}

		// endIdx: first seg with StartUTC > toT (we will stop before it)
		toT := time.Unix(0, toNs).UTC()
		j := sort.Search(len(segs), func(i int) bool {
			return segs[i].StartUTC.After(toT)
		})
		// We may still need to scan j-1 (already included). We'll set endIdx=j,
		// and rely on monotonicity intra-file to stop early when ts > to.
		endIdx = j
		if endIdx < startIdx {
			endIdx = startIdx
		}
		if endIdx > len(segs) {
			endIdx = len(segs)
		}
	} else {
		// default: scan all files
		startIdx = 0
		endIdx = len(segs)
	}

	// Clamp files scanned (see clampSegmentRange).
	var truncated bool
	startIdx, endIdx, truncated = clampSegmentRange(startIdx, endIdx, hasWindow, maxTraceFilesScanned)
	if truncated {
		diags["segments_truncated"] = true
	}
	diags["segments_selected"] = endIdx - startIdx

	// Create temp DB in trace root (simple + context-local).
	tmpName := ".trace_projection_" + newUUIDLike() + ".sqlite" + tmpSuffix
	tmpPath := filepath.Join(traceFolder, tmpName)

	db, err := openTraceSQLite(tmpPath)
	if err != nil {
		return nil, func() {}, diags, err
	}

	cleanup := func() {
		_ = db.Close()
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
	}

	if err := applyTraceSQLitePragmas(db); err != nil {
		cleanup()
		return nil, func() {}, diags, err
	}
	if err := createTraceSchema(db); err != nil {
		cleanup()
		return nil, func() {}, diags, err
	}

	// Insert window rows
	linesScanned := 0
	rowsInserted := 0
	parseErrs := 0
	dbErrs := 0
	scanErrs := 0
	filesOpened := 0
	bytesScanned := int64(0)
	resourceTruncated := false
	deadline := time.Now().Add(maxTraceBuildDuration)

	ins, err := db.Prepare(`
INSERT INTO trace_events(
  ts_ns, ts_rfc3339, context_id,
  trace_kind, family,
  intention_id, root_intention_id, parent_intention_id,
  msg_kind, from_context, to_context, cap, message_type, response_status, error_code,
  reason_code, user_text,
  message_truncated, message_bytes, message_sha256, payload_keys_json,
  intention_json, response_json, principal, actor
) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
`)
	if err != nil {
		cleanup()
		return nil, func() {}, diags, err
	}
	defer ins.Close()

segmentLoop:
	for idx := startIdx; idx < endIdx; idx++ {
		p := segs[idx].Path
		filesOpened++

		f, err := os.Open(p)
		if err != nil {
			continue
		}

		sc := bufio.NewScanner(f)
		// increase buffer (Scanner default is too small)
		buf := make([]byte, 256*1024)
		sc.Buffer(buf, maxTraceLineBytes)

		// monotonicity intra-file assumed
		for sc.Scan() {
			linesScanned++
			line := sc.Bytes()
			bytesScanned += int64(len(line)) + 1
			if linesScanned > maxTraceLinesScanned || bytesScanned > maxTraceBytesScanned || time.Now().After(deadline) {
				resourceTruncated = true
				break
			}
			if len(line) == 0 {
				continue
			}
			// Parse line without introducing a second TraceWire struct
			tw, tsNs, intentionStr, responseStr, ok := parseTraceLine(line, includePayloads)
			if !ok {
				parseErrs++
				continue
			}

			// Window check
			if hasWindow {
				if tsNs < fromNs {
					continue
				}
				if tsNs > toNs {
					// monotonic: stop reading this file
					break
				}
			}

			// heavy fields: store only if present AND caller requested include_payloads
			var intentionJSON any = nil
			var responseJSON any = nil
			var payloadKeysJSON any = nil
			if len(tw.PayloadKeys) > 0 {
				if encoded, err := json.Marshal(tw.PayloadKeys); err == nil {
					payloadKeysJSON = string(encoded)
				}
			}
			if includePayloads {
				if strings.TrimSpace(intentionStr) != "" {
					intentionJSON = intentionStr
				}
				if strings.TrimSpace(responseStr) != "" {
					responseJSON = responseStr
				}
			}

			// Insert
			if _, err := ins.Exec(
				tsNs,
				tw.Timestamp,
				strings.TrimSpace(tw.ContextID),

				strings.TrimSpace(tw.TraceKind),
				strings.TrimSpace(tw.Family),

				strings.TrimSpace(tw.IntentionId),
				strings.TrimSpace(tw.RootIntentionId),
				strings.TrimSpace(tw.ParentIntentionId),

				strings.TrimSpace(tw.MsgKind),
				strings.TrimSpace(tw.FromContext),
				strings.TrimSpace(tw.ToContext),
				strings.TrimSpace(tw.Capacity),
				strings.TrimSpace(tw.MessageType),
				strings.TrimSpace(tw.ResponseStatus),
				strings.TrimSpace(tw.ErrorCode),
				strings.TrimSpace(tw.ReasonCode),
				tw.UserText,
				tw.MessageTruncated,
				tw.MessageBytes,
				strings.TrimSpace(tw.MessageSHA256),
				payloadKeysJSON,

				intentionJSON,
				responseJSON,
				strings.TrimSpace(tw.Principal),
				strings.TrimSpace(tw.Actor),
			); err != nil {
				dbErrs++
				continue
			}
			rowsInserted++
		}

		if err := sc.Err(); err != nil {
			scanErrs++
		}

		_ = f.Close()
		if resourceTruncated {
			break segmentLoop
		}

		// If hasWindow, we can also early-stop whole loop if next segment starts after to
		// (because segment start times are monotone across files).
		if hasWindow && idx+1 < endIdx {
			if segs[idx+1].StartUTC.After(time.Unix(0, toNs).UTC()) {
				break
			}
		}
	}

	diags["files_opened"] = filesOpened
	diags["lines_scanned"] = linesScanned
	diags["bytes_scanned"] = bytesScanned
	diags["rows_inserted"] = rowsInserted
	diags["parse_errors"] = parseErrs
	diags["db_errors"] = dbErrs
	diags["scan_errors"] = scanErrs
	if resourceTruncated {
		diags["resource_truncated"] = true
	}

	return db, cleanup, diags, nil
}

// listTraceSegments
//
// Functional role (Brique DSL):
// - >sequence:
//   - list directory entries in the trace root
//   - keep only trace JSONL segment filenames matching the naming convention
//   - parse segment start timestamps from filenames
//   - sort segments by start timestamp
//   - return the ordered segment list
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - reads directory entries under `traceRoot`.
//
// Inputs:
// - traceRoot string.
//
// Outputs:
// - returns ([]traceSegment, error).
//
// Contract:
// - Returns exactly one `([]traceSegment, error)` pair.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func listTraceSegments(traceRoot string) ([]traceSegment, error) {
	ents, err := os.ReadDir(traceRoot)
	if err != nil {
		return nil, err
	}
	segs := make([]traceSegment, 0, len(ents))

	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := strings.TrimSpace(e.Name())
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		if !strings.HasPrefix(name, traceSegPrefix) || !strings.HasSuffix(name, traceSegSuffix) {
			continue
		}

		// Extract timestamp portion between prefix and suffix
		tsPart := strings.TrimSuffix(strings.TrimPrefix(name, traceSegPrefix), traceSegSuffix)
		tsPart = strings.TrimSpace(tsPart)
		if tsPart == "" {
			continue
		}

		t, err := time.Parse(traceSegLayout, tsPart)
		if err != nil {
			continue
		}
		// writer uses UTC, but layout includes zone; normalize to UTC for ordering
		t = t.UTC()

		segs = append(segs, traceSegment{
			Path:     filepath.Join(traceRoot, name),
			ID:       name,
			StartUTC: t,
		})
	}

	sort.Slice(segs, func(i, j int) bool {
		return segs[i].StartUTC.Before(segs[j].StartUTC)
	})
	return segs, nil
}

// openTraceSQLite
//
// Functional role (Brique DSL):
// - >sequence:
//   - escape the SQLite file path into a DSN
//   - open the SQLite handle with pragma parameters
//   - ping the database with a bounded timeout
//   - return the connected SQLite handle
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - opens a SQLite database handle for `absPath`.
//
// Inputs:
// - absPath string.
//
// Outputs:
// - returns (*sql.DB, error).
//
// Contract:
// - Returns exactly one `(*sql.DB, error)` pair.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func openTraceSQLite(absPath string) (*sql.DB, error) {
	// modernc.org/sqlite expects a DSN; use file: + escaped path
	escaped := url.PathEscape(absPath)
	escaped = strings.ReplaceAll(escaped, "%2F", "/")
	escaped = strings.ReplaceAll(escaped, "%2f", "/")

	dsn := "file:" + escaped +
		fmt.Sprintf("?_pragma=busy_timeout(%d)", defaultBusyTimeoutM) +
		"&_pragma=foreign_keys(ON)" +
		"&_pragma=journal_mode(WAL)" +
		"&_pragma=synchronous(NORMAL)" +
		"&_pragma=temp_store(MEMORY)"

	db, err := sql.Open(traceSQLiteDriverName, dsn)
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// applyTraceSQLitePragmas
//
// Functional role (Brique DSL):
// - >sequence:
//   - issue the SQLite pragma statements for the temporary trace workload
//   - ignore individual pragma execution failures
//   - return success
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - may mutate SQLite connection pragmas through `exec.Exec`.
//
// Inputs:
// - exec traceSQLExec.
//
// Outputs:
// - returns error.
//
// Contract:
// - Returns exactly one `error`.
// - Emits no response, trace, or outbound message.
// - Applies pragmas on a best-effort basis and always returns nil.

func applyTraceSQLitePragmas(exec traceSQLExec) error {
	stmts := []string{
		`PRAGMA foreign_keys = ON;`,
		`PRAGMA journal_mode = WAL;`,
		`PRAGMA synchronous = NORMAL;`,
		`PRAGMA temp_store = MEMORY;`,
		fmt.Sprintf(`PRAGMA busy_timeout = %d;`, defaultBusyTimeoutM),
		`PRAGMA cache_size = -20000;`,
	}
	for _, s := range stmts {
		_, _ = exec.Exec(s)
	}
	return nil
}

type traceSQLExec interface {
	Exec(query string, args ...any) (sql.Result, error)
}

// createTraceSchema
//
// Functional role (Brique DSL):
// - >sequence:
//   - create the trace metadata table
//   - initialize trace metadata rows
//   - create the projected trace events table
//   - create supporting indexes
//   - update metadata timestamps and DB UUID
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - creates and initializes SQLite tables, rows, and indexes through `exec.Exec`.
//
// Inputs:
// - exec traceSQLExec.
//
// Outputs:
// - returns error.
//
// Contract:
// - Returns exactly one `error`.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func createTraceSchema(exec traceSQLExec) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS trace_meta (
			key   TEXT PRIMARY KEY,
			value BLOB NOT NULL
		);`,
		`INSERT OR IGNORE INTO trace_meta(key, value) VALUES
			('schema_version',  '1'),
			('created_at_ms',   '0'),
			('last_rebuild_ms', '0'),
			('last_update_ms',  '0'),
			('engine_version',  ''),
			('db_uuid',         '');`,
		`CREATE TABLE IF NOT EXISTS trace_events (
			event_id      INTEGER PRIMARY KEY AUTOINCREMENT,

			ts_ns         INTEGER NOT NULL,
			ts_rfc3339    TEXT    NOT NULL,

			context_id    TEXT    NOT NULL,

			trace_kind    TEXT    NOT NULL,
			family        TEXT    NOT NULL,

			intention_id        TEXT,
			root_intention_id   TEXT,
			parent_intention_id TEXT,

			msg_kind      TEXT,
			from_context  TEXT,
			to_context    TEXT,
			cap           TEXT,
			message_type  TEXT,
			response_status TEXT,
			error_code    TEXT,

			reason_code   TEXT,
			user_text     TEXT,
			message_truncated INTEGER NOT NULL DEFAULT 0,
			message_bytes     INTEGER NOT NULL DEFAULT 0,
			message_sha256    TEXT,
			payload_keys_json TEXT,

			intention_json TEXT,
			response_json  TEXT,

			principal TEXT,
			actor     TEXT
		);`,

		`CREATE INDEX IF NOT EXISTS idx_trace_ts ON trace_events(ts_ns);`,
		`CREATE INDEX IF NOT EXISTS idx_trace_ctx_ts ON trace_events(context_id, ts_ns);`,

		`CREATE INDEX IF NOT EXISTS idx_trace_intent ON trace_events(intention_id);`,
		`CREATE INDEX IF NOT EXISTS idx_trace_intent_ts ON trace_events(intention_id, ts_ns);`,

		`CREATE INDEX IF NOT EXISTS idx_trace_root_intent_ts ON trace_events(root_intention_id, ts_ns);`,
		`CREATE INDEX IF NOT EXISTS idx_trace_parent_intent_ts ON trace_events(parent_intention_id, ts_ns);`,

		`CREATE INDEX IF NOT EXISTS idx_trace_kind_ts ON trace_events(trace_kind, ts_ns);`,
		`CREATE INDEX IF NOT EXISTS idx_trace_family_ts ON trace_events(family, ts_ns);`,
		`CREATE INDEX IF NOT EXISTS idx_trace_reason_ts ON trace_events(reason_code, ts_ns);`,
		`CREATE INDEX IF NOT EXISTS idx_trace_ctx_kind_ts ON trace_events(context_id, trace_kind, ts_ns);`,
	}
	for _, s := range stmts {
		if _, err := exec.Exec(s); err != nil {
			return err
		}
	}
	// best-effort meta update
	_, _ = exec.Exec(`UPDATE trace_meta SET value=? WHERE key='created_at_ms'`, fmt.Sprintf("%d", time.Now().UTC().UnixMilli()))
	_, _ = exec.Exec(`UPDATE trace_meta SET value=? WHERE key='db_uuid'`, newUUIDLike())
	return nil
}

// traceQueryEvents
//
// Functional role (Brique DSL):
// - >sequence:
//   - build the trace-events SELECT projection
//   - append the optional time-window predicate
//   - append supported exact-match filters
//   - apply ordering, limit, and offset
//   - scan rows into serializable event maps
//   - optionally include raw payload JSON strings
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - reads rows from the temporary SQLite projection database.
//
// Inputs:
// - db *sql.DB, hasWindow bool, fromNs, toNs int64, filters map[string]any, orderBy string, limit, offset int, includePayloads bool.
//
// Outputs:
// - returns ([]map[string]any, error).
//
// Contract:
// - Returns exactly one `([]map[string]any, error)` pair.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func traceQueryEvents(db *sql.DB, hasWindow bool, fromNs, toNs int64, filters map[string]any, orderBy string, limit, offset int, includePayloads bool) ([]map[string]any, error) {
	// select surface
	cols := []string{
		"event_id",
		"ts_ns",
		"ts_rfc3339",
		"context_id",
		"family",
		"trace_kind",
		"msg_kind",
		"from_context",
		"to_context",
		"cap",
		"message_type",
		"response_status",
		"error_code",
		"intention_id",
		"root_intention_id",
		"parent_intention_id",
		"reason_code",
		"user_text",
		"message_truncated",
		"message_bytes",
		"message_sha256",
		"payload_keys_json",
		"principal",
		"actor",
	}
	if includePayloads {
		cols = append(cols, "intention_json", "response_json")
	}

	var (
		sb   strings.Builder
		args []any
	)

	sb.WriteString("SELECT ")
	sb.WriteString(strings.Join(cols, ","))
	sb.WriteString(" FROM trace_events WHERE 1=1")
	// time window
	if hasWindow {
		sb.WriteString(" AND ts_ns >= ? AND ts_ns <= ?")
		args = append(args, fromNs, toNs)
	}

	// filters
	appendTraceFilters(&sb, &args, filters)

	// order + limit/offset
	sb.WriteString(" ORDER BY ")
	sb.WriteString(strings.TrimSpace(orderBy))
	sb.WriteString(" LIMIT ? OFFSET ?")
	args = append(args, limit, offset)

	rows, err := db.Query(sb.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]map[string]any, 0, limit)
	for rows.Next() {
		// scan dynamically based on includePayloads
		var (
			eventID   int64
			tsNs      int64
			tsRFC3339 string
			ctxID     string
			family    string
			traceKind string
			msgKind   sql.NullString
			fromCtx   sql.NullString
			toCtx     sql.NullString
			capName   sql.NullString
			msgType   sql.NullString
			respState sql.NullString
			errorCode sql.NullString

			intID    sql.NullString
			rootID   sql.NullString
			parentID sql.NullString

			reason           sql.NullString
			userTx           sql.NullString
			messageTruncated bool
			messageBytes     int64
			messageSHA256    sql.NullString
			payloadKeysJSON  sql.NullString
			principal        sql.NullString
			actor            sql.NullString

			intJSON sql.NullString
			respJS  sql.NullString
		)

		if includePayloads {
			if err := rows.Scan(
				&eventID, &tsNs, &tsRFC3339, &ctxID,
				&family, &traceKind, &msgKind,
				&fromCtx, &toCtx, &capName, &msgType, &respState, &errorCode,
				&intID, &rootID, &parentID,
				&reason, &userTx,
				&messageTruncated, &messageBytes, &messageSHA256, &payloadKeysJSON,
				&principal, &actor,
				&intJSON, &respJS,
			); err != nil {
				continue
			}
		} else {
			if err := rows.Scan(
				&eventID, &tsNs, &tsRFC3339, &ctxID,
				&family, &traceKind, &msgKind,
				&fromCtx, &toCtx, &capName, &msgType, &respState, &errorCode,
				&intID, &rootID, &parentID,
				&reason, &userTx,
				&messageTruncated, &messageBytes, &messageSHA256, &payloadKeysJSON,
				&principal, &actor,
			); err != nil {
				continue
			}
		}

		m := map[string]any{
			circulation.KeyEventId:   eventID,
			circulation.KeyTsNs:      tsNs,
			circulation.KeyTsRFC3339: tsRFC3339,
			circulation.KeyContextId: ctxID,

			circulation.KeyFamily:    family,
			circulation.KeyTraceKind: traceKind,
		}

		if msgKind.Valid && msgKind.String != "" {
			m[circulation.KeyMsgKind] = msgKind.String
		}
		if fromCtx.Valid && fromCtx.String != "" {
			m[circulation.KeyFromContext] = fromCtx.String
		}
		if toCtx.Valid && toCtx.String != "" {
			m[circulation.KeyToContext] = toCtx.String
		}
		if capName.Valid && capName.String != "" {
			m[circulation.KeyCap] = capName.String
		}
		if msgType.Valid && msgType.String != "" {
			m[circulation.KeyType] = msgType.String
		}
		if respState.Valid && respState.String != "" {
			m[circulation.KeyStatus] = respState.String
		}
		if errorCode.Valid && errorCode.String != "" {
			m[circulation.KeyErrorCode] = errorCode.String
		}
		if intID.Valid && intID.String != "" {
			m[circulation.KeyIntentionId] = intID.String
		}
		if rootID.Valid && rootID.String != "" {
			m[circulation.KeyRootIntentionId] = rootID.String
		}
		if parentID.Valid && parentID.String != "" {
			m[circulation.KeyParentIntentionId] = parentID.String
		}
		if principal.Valid && principal.String != "" {
			m[circulation.KeyPrincipal] = principal.String
		}
		if actor.Valid && actor.String != "" {
			m[circulation.KeyActor] = actor.String
		}
		if reason.Valid && reason.String != "" {
			m[circulation.KeyReasonCode] = reason.String
		}
		if userTx.Valid && userTx.String != "" {
			m[circulation.KeyUserText] = userTx.String
		}
		if messageTruncated {
			m[circulation.KeyMessageTruncated] = true
			m[circulation.KeyMessageBytes] = messageBytes
			if messageSHA256.Valid && messageSHA256.String != "" {
				m[circulation.KeyMessageSHA256] = messageSHA256.String
			}
			if payloadKeysJSON.Valid && payloadKeysJSON.String != "" {
				var keys []string
				if json.Unmarshal([]byte(payloadKeysJSON.String), &keys) == nil {
					m[circulation.KeyPayloadKeys] = keys
				}
			}
		}

		if includePayloads {
			if intJSON.Valid && strings.TrimSpace(intJSON.String) != "" {
				m[circulation.KeyIntentionJSON] = intJSON.String
			}
			if respJS.Valid && strings.TrimSpace(respJS.String) != "" {
				m[circulation.KeyResponseJSON] = respJS.String
			}
		}

		out = append(out, m)
	}
	return out, nil
}

// traceQueryFacets
//
// Functional role (Brique DSL):
// - >sequence:
//   - aggregate projected events by trace kind
//   - aggregate projected events by family
//   - aggregate projected events by reason code
//   - aggregate projected events by message kind
//   - return deterministic facet buckets
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - reads aggregated rows from the temporary SQLite projection database.
//
// Inputs:
// - db *sql.DB, hasWindow bool, fromNs, toNs int64, filters map[string]any.
//
// Outputs:
// - returns (map[string]any, error).
//
// Contract:
// - Returns exactly one `(map[string]any, error)` pair.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func traceQueryFacets(db *sql.DB, hasWindow bool, fromNs, toNs int64, filters map[string]any) (map[string]any, error) {
	// Deterministic facet set (v1):
	// - by trace_kind
	// - by family
	// - by reason_code
	// - by msg_kind
	//
	// Each facet is an array of { value, count } sorted by count desc, value asc.

	type pair struct {
		Value string `json:"value"`
		Count int64  `json:"count"`
	}

	run := func(col string) ([]pair, error) {
		var sb strings.Builder
		var args []any

		sb.WriteString("SELECT COALESCE(")
		sb.WriteString(col)
		sb.WriteString(", '') AS v, COUNT(1) AS c FROM trace_events WHERE 1=1")

		if hasWindow {
			sb.WriteString(" AND ts_ns >= ? AND ts_ns <= ?")
			args = append(args, fromNs, toNs)
		}
		appendTraceFilters(&sb, &args, filters)

		sb.WriteString(" GROUP BY v ORDER BY c DESC, v ASC")

		rows, err := db.Query(sb.String(), args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var out []pair
		for rows.Next() {
			var v string
			var c int64
			if err := rows.Scan(&v, &c); err != nil {
				continue
			}
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			out = append(out, pair{Value: v, Count: c})
		}
		return out, nil
	}

	byTraceKind, err := run("trace_kind")
	if err != nil {
		return nil, err
	}
	byFamily, err := run("family")
	if err != nil {
		return nil, err
	}
	byReason, err := run("reason_code")
	if err != nil {
		return nil, err
	}
	byMsgKind, err := run("msg_kind")
	if err != nil {
		return nil, err
	}
	byPrincipal, err := run("principal")
	if err != nil {
		return nil, err
	}

	byCap, err := run("cap")
	if err != nil {
		return nil, err
	}

	return map[string]any{
		circulation.KeyTraceKind:  byTraceKind,
		circulation.KeyFamily:     byFamily,
		circulation.KeyReasonCode: byReason,
		circulation.KeyMsgKind:    byMsgKind,
		circulation.KeyPrincipal:  byPrincipal,
		circulation.KeyCap:        byCap,
	}, nil
}

// appendTraceFilters
//
// Functional role (Brique DSL):
// - >sequence:
//   - inspect supported filter keys in the provided map
//   - append exact-match SQL predicates for non-empty filter values
//   - append matching bind arguments
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - mutates the SQL builder and bind-args slice.
//
// Inputs:
// - sb *strings.Builder, args *[]any, filters map[string]any.
//
// Outputs:
// - no direct return value; observable outputs are side effects defined in this function.
//
// Contract:
// - Emits no response, trace, or outbound message.
// - Supports exact-match structural filters and a case-insensitive substring Capacity filter.

func appendTraceFilters(sb *strings.Builder, args *[]any, filters map[string]any) {
	if filters == nil {
		return
	}

	// Supported keys (must be circulation.Key*):
	// - intention_id, root_intention_id, parent_intention_id
	// - family, trace_kind, reason_code, msg_kind
	// - cap (case-insensitive substring)

	if s, ok := filters[circulation.KeyIntentionId].(string); ok && strings.TrimSpace(s) != "" {
		sb.WriteString(" AND intention_id = ?")
		*args = append(*args, strings.TrimSpace(s))
	}
	if s, ok := filters[circulation.KeyRootIntentionId].(string); ok && strings.TrimSpace(s) != "" {
		// Responses do not carry an Intention correlation object on the wire.
		// Select the intention ids that belong to the requested root first, then
		// return every event for those ids (including responses and family events).
		// The explicit intention_id branch keeps a root visible when an older trace
		// did not stamp root_intention_id on its root event.
		root := strings.TrimSpace(s)
		sb.WriteString(" AND intention_id IN (SELECT intention_id FROM trace_events WHERE root_intention_id = ? OR intention_id = ?)")
		*args = append(*args, root, root)
	}
	if s, ok := filters[circulation.KeyParentIntentionId].(string); ok && strings.TrimSpace(s) != "" {
		sb.WriteString(" AND parent_intention_id = ?")
		*args = append(*args, strings.TrimSpace(s))
	}
	if s, ok := filters[circulation.KeyPrincipal].(string); ok && strings.TrimSpace(s) != "" {
		sb.WriteString(" AND principal = ?")
		*args = append(*args, strings.TrimSpace(s))
	}
	if s, ok := filters[circulation.KeyFamily].(string); ok && strings.TrimSpace(s) != "" {
		sb.WriteString(" AND family = ?")
		*args = append(*args, strings.TrimSpace(s))
	}
	if s, ok := filters[circulation.KeyTraceKind].(string); ok && strings.TrimSpace(s) != "" {
		sb.WriteString(" AND trace_kind = ?")
		*args = append(*args, strings.TrimSpace(s))
	}
	if s, ok := filters[circulation.KeyCap].(string); ok && strings.TrimSpace(s) != "" {
		sb.WriteString(` AND LOWER(cap) LIKE ? ESCAPE '\'`)
		*args = append(*args, traceCapacityLikePattern(s))
	}
	if s, ok := filters[circulation.KeyReasonCode].(string); ok && strings.TrimSpace(s) != "" {
		sb.WriteString(" AND reason_code = ?")
		*args = append(*args, strings.TrimSpace(s))
	}
	if s, ok := filters[circulation.KeyMsgKind].(string); ok && strings.TrimSpace(s) != "" {
		sb.WriteString(" AND msg_kind = ?")
		*args = append(*args, strings.TrimSpace(s))
	}
}

func traceCapacityLikePattern(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	value = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(value)
	return "%" + value + "%"
}

// isAllowedTraceOrderBy
//
// Functional role (Brique DSL):
// - >sequence:
//   - normalize the requested ordering string
//   - compare it to the whitelisted SQL order clauses
//   - return whether the ordering is allowed
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
// - s string.
//
// Outputs:
// - returns bool.
//
// Contract:
// - Returns exactly one boolean.
// - Emits no response, trace, or outbound message.
// - Accepts only `ts_ns asc` and `ts_ns desc`, case-insensitively.

func isAllowedTraceOrderBy(s string) bool {
	s = strings.TrimSpace(strings.ToLower(s))
	switch s {
	case "ts_ns asc", "ts_ns desc":
		return true
	default:
		return false
	}
}

// isSQLiteBusy
//
// Functional role (Brique DSL):
// - >sequence:
//   - >if the error is nil: return false
//   - lowercase the error text
//   - detect SQLite busy or locked markers
//   - return busy-detection result
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
// - err error.
//
// Outputs:
// - returns bool.
//
// Contract:
// - Returns exactly one boolean.
// - Emits no response, trace, or outbound message.
// - Returns `true` only when the error text indicates a busy or locked SQLite database.

func isSQLiteBusy(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "busy") || strings.Contains(s, "locked") || strings.Contains(s, "database is locked")
}

// clampSegmentRange bounds a scan to at most max segments. Without a window
// it keeps the most recent ones (the oldest are the least useful); with a
// window it keeps the earliest segments of that window.
func clampSegmentRange(start, end int, hasWindow bool, max int) (int, int, bool) {
	if end-start <= max {
		return start, end, false
	}
	if hasWindow {
		return start, start + max, true
	}
	return end - max, end, true
}

// traceContentKeys are the event fields that derive from message content. The
// handler removes them for a caller without trace/events/payloads instead of
// trusting that the request did not ask for them.
var traceContentKeys = []string{
	circulation.KeyUserText, circulation.KeyPayloadKeys, circulation.KeyMessageSHA256,
	circulation.KeyMessageBytes, circulation.KeyMessageTruncated, circulation.KeyIntentionJSON, circulation.KeyResponseJSON,
}

func stripTraceContent(events []map[string]any) {
	for _, event := range events {
		for _, key := range traceContentKeys {
			delete(event, key)
		}
	}
}
