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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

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
	if !ascending && rootIDs == nil {
		return traceReadNewestFirst(segs, hasWindow, fromNs, toNs, filters, limit, offset, includePayloads, deadline, diags)
	}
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

// traceReadNewestFirst reads a page in ts_ns DESC from the newest segment backwards (review E-01, E-05): each segment is
// scanned in its own order and keeps only the last events it still needs, and the read stops once offset+limit events
// match. A bound (lines, bytes, time) therefore cuts the oldest part of the trace, never the newest. A root_intention_id
// filter is not read this way: it discovers the intentions of a flow in the order they happened.
func traceReadNewestFirst(segs []traceSegment, hasWindow bool, fromNs, toNs int64, filters map[string]any, limit, offset int, includePayloads bool, deadline time.Time, diags map[string]any) ([]map[string]any, map[string]any, error) {
	keep := limit + offset
	newest := make([]map[string]any, 0, minInt(keep, maxTraceInspectLimit)) // newest first
	matched := 0
	var scan traceScanDiagnostics
	resourceTruncated := false
	for i := len(segs) - 1; i >= 0 && len(newest) < keep; i-- {
		need := keep - len(newest)
		ring := make([]map[string]any, 0, minInt(need, maxTraceInspectLimit))
		ringStart := 0
		truncated, err := scanTraceSegmentsInto(&scan, segs[i:i+1], hasWindow, fromNs, toNs, includePayloads, deadline, func(segment string, lineNo int, tw circulation.TraceWire, tsNs int64, intentionJSON, responseJSON string) bool {
			if !traceWireMatchesFilters(tw, filters, nil) {
				return true
			}
			matched++
			event := traceWireEvent(segment, lineNo, tw, tsNs, intentionJSON, responseJSON, includePayloads)
			if len(ring) < need {
				ring = append(ring, event)
			} else {
				ring[ringStart] = event
				ringStart = (ringStart + 1) % need
			}
			return true
		})
		if err != nil {
			return nil, diags, err
		}
		for j := len(ring) - 1; j >= 0; j-- { // the newest of the segment first
			newest = append(newest, ring[(ringStart+j)%len(ring)])
		}
		if truncated {
			resourceTruncated = true
			break
		}
	}
	diags["read_order"] = "newest_first"
	diags["files_scanned"] = scan.files
	diags["lines_scanned"] = scan.lines
	diags["bytes_scanned"] = scan.bytes
	diags["parse_errors"] = scan.parseErrors
	diags["events_matched"] = matched
	if resourceTruncated {
		diags["resource_truncated"] = true
	}
	start := minInt(offset, len(newest))
	end := minInt(start+limit, len(newest))
	return newest[start:end], diags, nil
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
	cut := 0
	for i, source := range sources {
		if time.Now().After(deadline) {
			unscanned++
			continue
		}
		// Each Context gets an even share of what is left (review E-02): a large trace no longer takes the budget of the
		// Contexts after it, and what a small one leaves goes to the next.
		folderDeadline := traceFolderDeadline(time.Now(), deadline, len(sources)-i)
		events, folderDiags, err := traceReadEventsFromFolders([]traceFolderSource{source}, hasWindow, fromNs, toNs, filters, orderBy, needed, 0, includePayloads, folderDeadline)
		if truncated, _ := folderDiags["resource_truncated"].(bool); truncated {
			diags["resource_truncated"] = true
			cut++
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
	if cut > 0 {
		diags["trace_folders_truncated"] = cut
	}
	return combined[start:end], diags, nil
}

// traceFolderDeadline is the end of the share of one Context among the remaining ones in an instance read.
func traceFolderDeadline(now, deadline time.Time, remaining int) time.Time {
	if remaining <= 1 || !now.Before(deadline) {
		return deadline
	}
	return now.Add(deadline.Sub(now) / time.Duration(remaining))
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
	truncated, err := scanTraceSegmentsInto(&d, segs, hasWindow, fromNs, toNs, includePayloads, deadline, visit)
	return truncated, d, err
}

// scanTraceSegmentsInto scans like scanTraceSegments and counts into d, so that several scans share the bounds of one read.
func scanTraceSegmentsInto(d *traceScanDiagnostics, segs []traceSegment, hasWindow bool, fromNs, toNs int64, includePayloads bool, deadline time.Time, visit func(string, int, circulation.TraceWire, int64, string, string) bool) (bool, error) {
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
			if d.lines > maxTraceLinesScanned || d.bytes > traceBytesScannedLimit || time.Now().After(deadline) {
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
				return false, nil
			}
		}
		if err := sc.Err(); err != nil {
			_ = f.Close()
			return false, err
		}
		_ = f.Close()
		if stopAll {
			return true, nil
		}
	}
	return false, nil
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
