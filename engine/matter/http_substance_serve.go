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
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

// handleSubstance
//
// Functional role (Brique DSL):
// - >sequence:
//   - parse request RID from `/substance/<rid>`
//   - require query token and resolve lease
//   - reject expired or token-mismatched leases
//   - branch on lease mode:
//     - `read` -> require `GET`, revalidate revision, stream file, then close lease
//     - `write` -> require `PUT`, receive upload and finalize through matter control-plane
//   - emit HTTP problem payloads on refusal paths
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
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - HTTP payload body for successful reads or writes.
// - On error:
//   - `circulation.KeyOK`
//   - `circulation.KeyReason`
//   - `circulation.KeyStatus`
//   - `circulation.KeyDetail`
//
// Produced Trace:
// - Valid:
//   - trace fields may be emitted indirectly by `traceLease`, `closeLease`, `serveFile`, and `receiveAndCommit`.
// - On error:
//   - trace fields may be emitted indirectly by `closeLease` on expiration or failure.
//
// Produced Outbound Message:
// - Valid:
//   - kind, ts, and trace may be emitted indirectly for lease lifecycle tracing.
// - On error:
//   - kind, ts, and trace may be emitted indirectly for lease lifecycle tracing.
//
// State/Storage Effects:
// - reads lease state from memory.
// - may stream file bytes to the HTTP response.
// - may receive upload bytes and finalize a write lease.
// - may close the lease after request completion or failure.
//
// Inputs:
//
// - w http.ResponseWriter, r *http.Request.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Request authorization is lease-scoped only: RID, token, expiry, method, and revision binding must match.
//

func (g *HTTPSubstanceGetter) handleSubstance(w http.ResponseWriter, r *http.Request) {
	// Path: /substance/<rid>
	rid := strings.TrimPrefix(r.URL.Path, substancePathPrefix)
	if rid == "" || strings.Contains(rid, "/") {
		writeProblem(w, http.StatusBadRequest, "bad_rid", rid, "", map[string]any{})
		return
	}

	// During the local transition both forms are accepted. Once a public URL is
	// configured only the header is accepted, so the token cannot enter proxy
	// access logs, browser history or Referer.
	tok := bearerToken(r.Header.Get("Authorization"))
	if tok == "" && g.publicURL == "" {
		tok = r.URL.Query().Get("tok")
	}
	if tok == "" {
		if g.publicURL != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeProblem(w, http.StatusUnauthorized, "missing_tok", rid, "", map[string]any{})
		return
	}

	// Lookup lease
	lz := g.getLease(rid)
	if lz == nil {
		if g.publicURL != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeProblem(w, http.StatusNotFound, "unknown_rid", rid, "", map[string]any{})
		return
	}
	now := g.currentTime()
	if lz.expired(now) {
		g.closeLease(rid, "expired")
		if g.publicURL != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeProblem(w, http.StatusUnauthorized, "expired", rid, "", map[string]any{})
		return
	}
	if subtleStringNe(tok, lz.tok) {
		if g.publicURL != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeProblem(w, http.StatusUnauthorized, "invalid_tok", rid, "", map[string]any{})
		return
	}
	// The right of an external caller is checked again on every use (phase 4 bis).
	if !g.allowed(lz) {
		g.traceLease(circulation.ValueTraceLeaseFail, lz.srcIntentionID, lz, map[string]any{
			"status": http.StatusForbidden, "reason": "revoked", "matter_id": lz.matter,
		})
		g.closeLease(rid, "revoked")
		writeProblem(w, http.StatusForbidden, "forbidden", rid, "", map[string]any{})
		return
	}
	if !g.renewLease(lz) {
		g.closeLease(rid, "max_life")
		if g.publicURL != "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		writeProblem(w, http.StatusUnauthorized, "expired", rid, "", map[string]any{})
		return
	}
	select {
	case g.transferSlots <- struct{}{}:
		defer func() { <-g.transferSlots }()
	default:
		w.Header().Set("Retry-After", "1")
		writeProblem(w, http.StatusServiceUnavailable, "transfer_capacity", rid, "", map[string]any{})
		return
	}

	switch lz.mode {
	case leaseRead:
		if r.Method != http.MethodGet {
			writeProblem(w, http.StatusMethodNotAllowed, "method_not_allowed", rid, "GET", map[string]any{})
			return
		}
		// TOCTOU defense (read): check rev right before serving.
		if !g.revStillValidLease(lz) {
			g.closeLease(rid, "stale")
			writeProblem(w, http.StatusConflict, "stale", rid, "", map[string]any{})
			return
		}
		if g.serveFile(w, r, lz) {
			g.closeLease(rid, "read_done")
		}
		return

	case leaseWrite, leaseAppend:
		if r.Method != http.MethodPut {
			writeProblem(w, http.StatusMethodNotAllowed, "method_not_allowed", rid, "PUT", map[string]any{})
			return
		}
		if !g.revStillValidLease(lz) {
			g.closeLease(rid, "stale")
			writeProblem(w, http.StatusConflict, "stale", rid, "", map[string]any{})
			return
		}
		if lz.owner.diskLow() {
			g.closeLease(rid, "disk_space_low")
			writeProblem(w, http.StatusInsufficientStorage, "disk_space_low", rid, "", map[string]any{})
			return
		}
		if status := g.claimWriteLease(rid, lz); status != "" {
			if status == "expired" {
				g.closeLease(rid, status)
				writeProblem(w, http.StatusUnauthorized, status, rid, "", map[string]any{})
				return
			}
			writeProblem(w, http.StatusConflict, status, rid, "", map[string]any{})
			return
		}
		g.receiveAndCommit(w, r, lz)
		// close is done inside receiveAndCommit on success/failure
		return

	default:
		writeProblem(w, http.StatusInternalServerError, "bad_lease", rid, "", map[string]any{})
		return
	}
}

func bearerToken(header string) string {
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

// claimWriteLease marks a write lease as actively uploading. The sweeper does
// not expire active uploads, and a lease accepts at most one PUT.
func (g *HTTPSubstanceGetter) claimWriteLease(rid string, expected *lease) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	lz := g.leases[rid]
	if lz == nil || lz != expected {
		return "unknown_rid"
	}
	if lz.expired(g.currentTime()) {
		return "expired"
	}
	if lz.uploading {
		return "upload_in_progress"
	}
	lz.uploading = true
	maxDuration := g.uploadMaxDuration
	if maxDuration <= 0 {
		maxDuration = defaultUploadMaxDuration
	}
	now := g.currentTime()
	deadline := now.Add(maxDuration)
	if !lz.maxExpires.IsZero() && deadline.After(lz.maxExpires) {
		deadline = lz.maxExpires
	}
	if !deadline.After(now) {
		lz.uploading = false
		return "expired"
	}
	lz.uploadDeadline = deadline
	return ""
}

func (g *HTTPSubstanceGetter) bindUploadBody(lz *lease, body io.Closer) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	current := g.leases[lz.rid]
	if current != lz || !lz.uploading || lz.uploadDeadline.IsZero() {
		return false
	}
	lz.uploadBody = body
	return true
}

func (g *HTTPSubstanceGetter) finishUploadBody(lz *lease) {
	g.mu.Lock()
	if g.leases[lz.rid] == lz {
		lz.uploadBody = nil
		lz.uploadDeadline = time.Time{}
	}
	g.mu.Unlock()
}

type uploadDeadlineReader struct {
	reader     io.Reader
	controller *http.ResponseController
	idle       time.Duration
	maximum    time.Time
}

func (reader *uploadDeadlineReader) Read(buffer []byte) (int, error) {
	deadline := time.Now().Add(reader.idle)
	if deadline.After(reader.maximum) {
		deadline = reader.maximum
	}
	if err := reader.controller.SetReadDeadline(deadline); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return 0, err
	}
	return reader.reader.Read(buffer)
}

// getLease
//
// Functional role (Brique DSL):
// - read one lease pointer from registry under read lock.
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
// - reads the in-memory lease registry under a read lock.
//
// Inputs:
//
// - rid string.
//
//
// Outputs:
//
// - returns *lease.
//
//
// Contract:
// - Returns `nil` when the RID is unknown.
//

func (g *HTTPSubstanceGetter) getLease(rid string) *lease {
	g.mu.RLock()
	lz := g.leases[rid]
	g.mu.RUnlock()
	return lz
}

// revStillValid
//
// Functional role (Brique DSL):
// - compare expected revision against current catalog brique revision for one matter.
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
// - reads the matter catalog through `catalogGetMatter`.
//
// Inputs:
//
// - matterID string, expected int64.
//
//
// Outputs:
//
// - returns bool.
//
//
// Contract:
// - Missing matter, missing brique block, or missing revision all fail closed as invalid revision binding.
//

func (g *HTTPSubstanceGetter) revStillValid(matterID string, expected int64) bool {
	return revStillValidFor(g.ml, matterID, expected)
}

func (g *HTTPSubstanceGetter) revStillValidLease(lz *lease) bool {
	// we read rev from catalog brique.rev (projected) to keep O(1).
	owner := g.ownerOf(lz)
	if owner == nil || lz == nil || lz.matter == "" {
		return false
	}
	return revStillValidFor(owner, lz.matter, lz.rev)
}

func revStillValidFor(owner *MatterLoop, matterID string, expected int64) bool {
	if owner == nil || matterID == "" {
		return false
	}
	e, ok := owner.catalogGetMatter(matterID)
	if !ok {
		return false
	}
	syn := e.Brique
	if syn == nil {
		return false
	}
	raw, ok := syn[circulation.KeyRevision]
	if !ok {
		// if rev not present, treat as mismatch (strict)
		return false
	}
	cur := shared.AnyToInt64(raw)
	return cur == expected
}

func (g *HTTPSubstanceGetter) ownerOf(lz *lease) *MatterLoop {
	if lz != nil && lz.owner != nil {
		return lz.owner
	}
	if g != nil {
		return g.ml
	}
	return nil
}

// serveFile
//
// Functional role (Brique DSL):
// - stream leased substance file bytes to HTTP response for a valid read lease.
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
//   - HTTP body bytes are streamed to `w` on success.
// - On error:
//   - HTTP problem payloads are written via `writeProblem`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - raw file bytes in the HTTP response body.
// - On error:
//   - `circulation.KeyOK`
//   - `circulation.KeyReason`
//   - `circulation.KeyStatus`
//   - `circulation.KeyDetail`
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - opens and streams the leased substance file to the HTTP response.
//
// Inputs:
//
// - w http.ResponseWriter, _ *http.Request, lz *lease.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Missing substance file yields HTTP problem response; successful responses expose `Content-Length` when stat is available.
//

func (g *HTTPSubstanceGetter) serveFile(w http.ResponseWriter, r *http.Request, lz *lease) bool {
	// Best-effort open + stream
	f, err := os.Open(lz.substancePath)
	if err != nil {
		writeProblem(w, http.StatusNotFound, "data_missing", lz.rid, "", map[string]any{
			circulation.KeyFile: filepath.Base(lz.substancePath), circulation.KeyMatterID: lz.matter,
		})
		return false
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		writeProblem(w, http.StatusInternalServerError, "stat_failed", lz.rid, "", map[string]any{})
		return false
	}
	etag := fmt.Sprintf("\"brique-rev-%d\"", lz.rev)
	w.Header().Set("ETag", etag)
	if value := strings.TrimSpace(r.Header.Get("If-Range")); value != "" && value != etag {
		writeProblem(w, http.StatusConflict, "stale", lz.rid, "", map[string]any{})
		return false
	}
	total := st.Size()
	if lz.readRanged {
		total = lz.readLength
	}
	recheck := g.authorizationRecheck
	if recheck <= 0 || recheck > defaultAuthorizationRecheck {
		recheck = defaultAuthorizationRecheck
	}
	capture := &leaseResponseCapture{
		ResponseWriter: w,
		controller:     http.NewResponseController(w),
		writeIdle:      g.readIdleTimeout,
		authorize:      func() bool { return g.allowed(lz) },
		now:            g.currentTime,
		nextCheck:      g.currentTime().Add(recheck),
		recheck:        recheck,
	}
	if capture.writeIdle <= 0 {
		capture.writeIdle = defaultReadIdleTimeout
	}
	defer capture.clearWriteDeadline()
	if lz.readRanged {
		reader := io.NewSectionReader(f, lz.readOffset, lz.readLength)
		http.ServeContent(capture, r, filepath.Base(lz.substancePath), time.Time{}, reader)
	} else {
		http.ServeContent(capture, r, filepath.Base(lz.substancePath), time.Time{}, f)
	}
	if capture.revoked {
		g.traceLease(circulation.ValueTraceLeaseFail, lz.srcIntentionID, lz, map[string]any{
			"status": http.StatusForbidden, "reason": "revoked_during_transfer", "matter_id": lz.matter,
		})
		g.closeLease(lz.rid, "revoked")
		return false
	}
	status := capture.status
	if status == 0 {
		status = http.StatusOK
	}
	if status == http.StatusOK && capture.written == total {
		return true
	}
	if status != http.StatusPartialContent {
		return false
	}
	start, end, rangedTotal, ok := parseLeaseContentRange(w.Header().Get("Content-Range"))
	if !ok || rangedTotal != total || capture.written != end-start+1 {
		return false
	}
	return g.recordReadDelivery(lz, start, end+1, total)
}

type leaseResponseCapture struct {
	http.ResponseWriter
	controller *http.ResponseController
	writeIdle  time.Duration
	status     int
	written    int64
	authorize  func() bool
	now        func() time.Time
	nextCheck  time.Time
	recheck    time.Duration
	revoked    bool
}

func (w *leaseResponseCapture) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *leaseResponseCapture) Write(data []byte) (int, error) {
	if w.authorize != nil && w.now != nil && !w.now().Before(w.nextCheck) {
		if !w.authorize() {
			w.revoked = true
			return 0, errors.New("lease authorization revoked during transfer")
		}
		w.nextCheck = w.now().Add(w.recheck)
	}
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if w.controller != nil && w.writeIdle > 0 {
		_ = w.controller.SetWriteDeadline(time.Now().Add(w.writeIdle))
	}
	n, err := w.ResponseWriter.Write(data)
	w.written += int64(n)
	return n, err
}

func (w *leaseResponseCapture) clearWriteDeadline() {
	if w != nil && w.controller != nil {
		_ = w.controller.SetWriteDeadline(time.Time{})
	}
}

func parseLeaseContentRange(value string) (int64, int64, int64, bool) {
	var start, end, total int64
	if _, err := fmt.Sscanf(value, "bytes %d-%d/%d", &start, &end, &total); err != nil || start < 0 || end < start || total <= end {
		return 0, 0, 0, false
	}
	return start, end, total, true
}

func (g *HTTPSubstanceGetter) recordReadDelivery(lz *lease, start, end, total int64) bool {
	if g == nil || lz == nil || start < 0 || end <= start || end > total {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	current := g.leases[lz.rid]
	if current != lz {
		return false
	}
	intervals := append(append([]byteInterval(nil), lz.readDelivered...), byteInterval{start: start, end: end})
	slices.SortFunc(intervals, func(a, b byteInterval) int { return cmp.Compare(a.start, b.start) })
	merged := intervals[:0]
	for _, interval := range intervals {
		if len(merged) == 0 || interval.start > merged[len(merged)-1].end {
			merged = append(merged, interval)
			continue
		}
		if interval.end > merged[len(merged)-1].end {
			merged[len(merged)-1].end = interval.end
		}
	}
	lz.readDelivered = merged
	return len(merged) == 1 && merged[0].start == 0 && merged[0].end == total
}
