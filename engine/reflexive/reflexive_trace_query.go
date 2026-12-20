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
	"errors"
	"fmt"
	"strings"
	"time"

	"brique_engine/engine/circulation"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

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
// - Returns `true` only when the SQLite result code (primary part of an extended
//   code) is SQLITE_BUSY or SQLITE_LOCKED; the words of the message are not read.

func isSQLiteBusy(err error) bool {
	var failure *sqlite.Error
	if !errors.As(err, &failure) {
		return false
	}
	switch failure.Code() & 0xff {
	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
		return true
	}
	return false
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
