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
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// cleanTraceProjectionTemporaries removes the temporary databases (and their -wal and -shm files) a trace.inspect left
// in a trace folder. Never the trace segments, never the meaning projection, which is elsewhere.
func cleanTraceProjectionTemporaries(traceFolder string) {
	entries, err := os.ReadDir(traceFolder)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), traceProjectionTemporaryPrefix) {
			_ = os.Remove(filepath.Join(traceFolder, entry.Name()))
		}
	}
}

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
	var endIdx int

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

	// Create temp DB in trace root (simple + context-local). An interrupted engine leaves it: the reflexive family
	// removes it at its next start (cleanTraceProjectionTemporaries).
	tmpName := traceProjectionTemporaryPrefix + newUUIDLike() + ".sqlite" + tmpSuffix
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
