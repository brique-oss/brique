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
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	// Every read (one Context, statistics, facets) has a budget shorter than the time a caller such as the editor waits
	// (10 s without an answer): it answers with what it read and says so, rather than letting the caller give up. The margin covers the
	// encoding of the answer and its way back.
	maxTraceBuildDuration = 3500 * time.Millisecond
	// An instance-wide read shares one budget of the same length across every Context's trace.
	maxTraceInstanceDuration = maxTraceBuildDuration
)

// traceBytesScannedLimit is the byte bound of one events read (maxTraceBytesScanned); a test lowers it.
var traceBytesScannedLimit int64 = maxTraceBytesScanned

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
		if raw, present := in.Params[circulation.KeyLimit]; present && raw != nil {
			v, ok := shared.AnyToInt(raw)
			if !ok {
				v = -1 // malformed: refused below as invalid_limit
			}
			limit = v
		}
		if raw, present := in.Params[circulation.KeyOffset]; present && raw != nil {
			v, ok := shared.AnyToInt(raw)
			if !ok {
				v = -1 // malformed: refused below as invalid_offset
			}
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
		if raw, present := in.Params[circulation.KeyTimeRange]; present && raw != nil {
			if _, isObject := raw.(map[string]any); !isObject {
				l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
					map[string]any{circulation.KeyReason: "invalid_time_range"},
					"time_range must be an object {from_ts_ns, to_ts_ns}",
				))
				return
			}
		}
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
			circulation.KeyDiagnostics: l.traceDiagnosticsFor(in, diags),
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
			circulation.KeyDiagnostics: l.traceDiagnosticsFor(in, diags),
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
				circulation.KeyDiagnostics: l.traceDiagnosticsFor(in, map[string]any{"trace_folder": traceFolder}),
				circulation.KeyFacets:      emptyTraceFacets(),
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
		payload[circulation.KeyDiagnostics] = l.traceDiagnosticsFor(in, diags)
		l.emitResponseOK(in, payload)
		return

	}
}

// emptyTraceFacets is the facets object of a Context without trace: the same
// keys as traceQueryFacets, each with no value.
func emptyTraceFacets() map[string]any {
	out := map[string]any{}
	for _, key := range []string{circulation.KeyTraceKind, circulation.KeyFamily, circulation.KeyReasonCode, circulation.KeyMsgKind, circulation.KeyPrincipal, circulation.KeyCap} {
		out[key] = []any{}
	}
	return out
}

// traceDiagnosticsFor keeps the engine's filesystem layout from an external
// caller: diagnostics.trace_folder becomes relative to the addressed Context,
// or is dropped when it lies outside it.
func (l *ReflexiveLoop) traceDiagnosticsFor(in circulation.Intention, diags map[string]any) map[string]any {
	if diags == nil || l.frame == nil || l.externalReadScope(in) == nil {
		return diags
	}
	folder, ok := diags["trace_folder"].(string)
	if !ok {
		return diags
	}
	rel, err := filepath.Rel(l.frame.ContextDir, folder)
	if err != nil || filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		delete(diags, "trace_folder")
		return diags
	}
	diags["trace_folder"] = filepath.ToSlash(rel)
	return diags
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

// traceProjectionTemporaryPrefix names the temporary database of a trace.inspect "facets" request.
const traceProjectionTemporaryPrefix = ".trace_projection_"

type traceSQLExec interface {
	Exec(query string, args ...any) (sql.Result, error)
}
