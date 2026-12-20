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
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
)

// receiveAndCommit
//
// Functional role (Brique DSL):
// - >sequence:
//   - ensure target matter directory exists
//   - stream bounded request body into lease temporary substance file
//   - emit upload trace
//   - revalidate expected revision
//   - delegate finalization to MatterLoop control-plane
//   - emit success response and completion trace, then close lease
//   - on any failure, remove temp file, emit failure response/trace, and close lease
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
//   - HTTP JSON success payload via `writeJSON`.
// - On error:
//   - HTTP problem payload via `failWrite` -> `writeProblem`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - `circulation.KeyOK`
//   - `circulation.KeyRevision`
//   - `circulation.KeyWarning` when finalize reports one.
// - On error:
//   - `circulation.KeyOK`
//   - `circulation.KeyReason`
//   - `circulation.KeyStatus`
//   - `circulation.KeyDetail`
//
// Produced Trace:
// - Valid:
//   - trace fields may be emitted indirectly by `traceLease`.
// - On error:
//   - trace fields may be emitted indirectly by `failWrite` and `closeLease`.
//
// Produced Outbound Message:
// - Valid:
//   - kind, ts, and trace when forwarding upload/done lease traces.
// - On error:
//   - kind, ts, and trace when forwarding failure or close traces.
//
// State/Storage Effects:
// - creates the target matter directory when absent.
// - writes uploaded bytes to the lease temporary substance file.
// - delegates final authoritative commit to `finalizeWriteLeaseAfterUpload`.
// - closes the lease on success or failure.
//
// Inputs:
//
// - w http.ResponseWriter, r *http.Request, lz *lease.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Data-plane writes only the temporary payload file; authoritative commit is delegated to `finalizeWriteLeaseAfterUpload`.
//

func (g *HTTPSubstanceGetter) receiveAndCommit(w http.ResponseWriter, r *http.Request, lz *lease) {
	// Ensure matter root exists (flat layout: shared by all matter ids)
	if err := os.MkdirAll(lz.matterRoot, 0o755); err != nil {
		g.failWrite(w, lz, http.StatusInternalServerError, "mkdir", err)
		return
	}
	if len(lz.stagedMatter) != 0 {
		if err := os.WriteFile(lz.tmpMatterPath, lz.stagedMatter, 0o644); err != nil {
			g.failWrite(w, lz, http.StatusInternalServerError, "stage_descriptor", err)
			return
		}
		lz.stagedMatter = nil
	} else if _, err := os.Stat(lz.tmpMatterPath); err != nil {
		g.failWrite(w, lz, http.StatusInternalServerError, "missing_descriptor", err)
		return
	}

	// Write tmp substance file
	tmpf, err := os.Create(lz.tmpSubstancePath)
	if err != nil {
		g.failWrite(w, lz, http.StatusInternalServerError, "tmp create", err)
		return
	}

	// Stream body -> tmp file
	maxBytes := g.maxUploadBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxUploadBytes
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	if !g.bindUploadBody(lz, r.Body) {
		_ = r.Body.Close()
		_ = tmpf.Close()
		g.failWrite(w, lz, http.StatusConflict, "upload_expired", nil)
		return
	}
	idleTimeout := g.uploadIdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = defaultUploadIdleTimeout
	}
	reader := &uploadDeadlineReader{reader: r.Body, controller: http.NewResponseController(w),
		idle: idleTimeout, maximum: lz.uploadDeadline}
	digest := sha256.New()
	n, cpErr := io.Copy(io.MultiWriter(&diskGuardWriter{next: tmpf, owner: lz.owner}, digest), reader)
	_ = r.Body.Close()
	g.finishUploadBody(lz)
	_ = tmpf.Sync()
	_ = tmpf.Close()
	if cpErr != nil {
		_ = os.Remove(lz.tmpSubstancePath)
		if errors.Is(cpErr, errUploadDiskLow) {
			g.failWrite(w, lz, http.StatusInsufficientStorage, "disk_space_low", nil)
			return
		}
		// Detect MaxBytesReader overflow reliably.
		var mbe *http.MaxBytesError
		if errors.As(cpErr, &mbe) {
			g.failWrite(w, lz, http.StatusRequestEntityTooLarge, "too_large", cpErr)
			return
		}
		if errors.Is(cpErr, http.ErrBodyReadAfterClose) {
			g.failWrite(w, lz, http.StatusBadRequest, "copy_failed", cpErr)
			return
		}
		g.failWrite(w, lz, http.StatusBadRequest, "copy_failed", cpErr)
		return
	}
	actualSHA256 := hex.EncodeToString(digest.Sum(nil))
	if lz.expectedSHA256 != "" && subtleStringNe(actualSHA256, lz.expectedSHA256) {
		_ = os.Remove(lz.tmpSubstancePath)
		g.failWrite(w, lz, http.StatusUnprocessableEntity, "sha256_mismatch", nil)
		return
	}

	g.traceLease(circulation.ValueTraceLeaseUpload, lz.srcIntentionID, lz, map[string]any{
		"bytes":     n,
		"matter_id": lz.matter,
	})

	// IMPORTANT: data-plane ends here.
	// We only receive bytes into the lease tmp file.
	// Finalization (atomic replace + matter.json commit + catalog rev bump) is delegated to
	// a control-plane function associated with matter.write.
	owner := g.ownerOf(lz)
	if owner == nil {
		_ = os.Remove(lz.tmpSubstancePath)
		g.failWrite(w, lz, http.StatusInternalServerError, "missing matter loop", nil)
		return
	}

	// The right may have been withdrawn while the body was uploading: nothing is
	// committed for a caller that no longer holds it.
	if !g.allowed(lz) {
		_ = os.Remove(lz.tmpSubstancePath)
		g.failWrite(w, lz, http.StatusForbidden, "forbidden", nil)
		return
	}

	// TOCTOU defense (write): after upload, re-check rev *just before finalize*.
	// finalizeWriteLeaseAfterUpload also checks, but we do it here to fail fast / cleaner HTTP.
	if !g.revStillValidLease(lz) {
		_ = os.Remove(lz.tmpSubstancePath)
		g.failWrite(w, lz, http.StatusConflict, "stale", nil)
		return
	}

	if lz.mode == leaseAppend {
		result, err := owner.finalizeAppendLeaseAfterUpload(lz, n)
		if err != nil {
			if _, journalErr := os.Stat(matterTransactionPath(lz.matterRoot, lz.matter)); journalErr == nil {
				g.failWrite(w, lz, http.StatusInternalServerError, "recovery_pending", err)
				return
			}
			_ = os.Remove(lz.tmpSubstancePath)
			if errors.Is(err, errWriteLeaseStale) {
				g.failWrite(w, lz, http.StatusConflict, "stale", err)
				return
			}
			g.failWrite(w, lz, http.StatusInternalServerError, "finalize_failed", err)
			return
		}
		result[circulation.KeyMessageSHA256] = actualSHA256
		writeJSON(w, http.StatusOK, result)
		g.traceLease(circulation.ValueTraceLeaseDone, lz.srcIntentionID, lz, map[string]any{"bytes": n, "matter_id": lz.matter})
		g.closeLease(lz.rid, "append_done")
		return
	}

	newRev, warning, err := owner.finalizeWriteLeaseAfterUpload(lz, n)
	if err != nil {
		// A journal means commit began. Preserve all staged files so startup can
		// deterministically roll the transaction forward.
		if _, journalErr := os.Stat(matterTransactionPath(lz.matterRoot, lz.matter)); journalErr == nil {
			g.failWrite(w, lz, http.StatusInternalServerError, "recovery_pending", err)
			return
		}
		_ = os.Remove(lz.tmpSubstancePath)
		if errors.Is(err, errWriteLeaseStale) {
			g.failWrite(w, lz, http.StatusConflict, "stale", err)
			return
		}
		g.failWrite(w, lz, http.StatusInternalServerError, "finalize_failed", err)
		return
	}

	resp := map[string]any{circulation.KeyOK: true, circulation.KeyRevision: newRev, circulation.KeyMessageSHA256: actualSHA256}
	if warning != "" {
		resp[circulation.KeyWarning] = warning
	}
	writeJSON(w, http.StatusOK, resp)

	g.traceLease(circulation.ValueTraceLeaseDone, lz.srcIntentionID, lz, map[string]any{
		"matter_id": lz.matter,
		"new_rev":   newRev,
		"warning":   warning,
	})
	g.closeLease(lz.rid, "write_done")
}

// failWrite
//
// Functional role (Brique DSL):
// - emit write-failure trace, write HTTP problem payload, and close failed write lease.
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
//   - HTTP problem payload via `writeProblem`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - `circulation.KeyOK`
//   - `circulation.KeyReason`
//   - `circulation.KeyStatus`
//   - `circulation.KeyDetail`
//
// Produced Trace:
// - Valid:
//   - trace fields may be emitted indirectly by `traceLease`.
// - On error:
//   - trace fields may be emitted indirectly by `traceLease`.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - kind, ts, and trace when forwarding the write-failure trace.
//
// State/Storage Effects:
// - emits a lease-failure trace.
// - writes an HTTP problem response.
// - closes the failed lease.
//
// Inputs:
//
// - w http.ResponseWriter, lz *lease, status int, reason string, err error.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Always closes the lease after emitting the failure response.
//

func (g *HTTPSubstanceGetter) failWrite(w http.ResponseWriter, lz *lease, status int, reason string, err error) {
	details := map[string]any{
		circulation.KeyMatterID: lz.matter,
		circulation.KeyRevision: lz.rev,
	}
	errorText := ""
	if err != nil {
		errorText = err.Error()
	}

	g.traceLease(circulation.ValueTraceLeaseFail, lz.srcIntentionID, lz, map[string]any{
		"status":    status,
		"reason":    reason,
		"matter_id": lz.matter,
		"rev":       lz.rev,
		"err":       errorText,
	})

	writeProblem(w, status, reason, lz.rid, "", details)
	g.closeLease(lz.rid, "fail:"+reason)
}

func leaseHTTPHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		header := writer.Header()
		header.Set("Cache-Control", "no-store")
		header.Set("Content-Security-Policy", "default-src 'none'; sandbox; frame-ancestors 'none'")
		header.Set("Cross-Origin-Resource-Policy", "same-origin")
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(request.URL.Path, substancePathPrefix) {
			header.Set("Content-Disposition", "attachment")
		}
		next.ServeHTTP(writer, request)
	})
}

// randTok
//
// Functional role (Brique DSL):
// - generate random URL-safe token for lease RID or bearer token fields.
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
// - reads random bytes from the system RNG.
//
// Inputs:
//
// - nBytes int.
//
//
// Outputs:
//
// - returns string.
//
//
// Contract:
// - Falls back to 18 random bytes when requested size is non-positive.
//

func randTok(nBytes int) (string, error) {
	if nBytes <= 0 {
		nBytes = 18
	}
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// writeJSON
//
// Functional role (Brique DSL):
// - write one JSON HTTP response with content type and status code.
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
//   - HTTP JSON payload with status code.
// - On error:
//   - none directly from this function.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - keys provided by `v`, serialized as JSON.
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
// - writes HTTP headers and a JSON body to the response writer.
//
// Inputs:
//
// - w http.ResponseWriter, status int, v any.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - JSON encoding errors are ignored after headers are sent.
//

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeProblem
//
// Functional role (Brique DSL):
// - normalize HTTP error payload with reason, status, RID, expected method, and detail map.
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
//   - HTTP JSON problem payload with status code.
// - On error:
//   - none directly from this function.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - `circulation.KeyOK`
//   - `circulation.KeyReason`
//   - `circulation.KeyStatus`
//   - `circulation.KeyDetail`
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
// - writes an HTTP JSON problem response.
//
// Inputs:
//
// - w http.ResponseWriter, status int, reason string, rid string, expect string, details map[string]any.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Always writes a JSON payload with `ok=false`.
//

func writeProblem(w http.ResponseWriter, status int, reason string, rid string, expect string, details map[string]any) {
	if details == nil {
		details = map[string]any{}
	}
	if rid != "" {
		details[circulation.KeyRID] = rid
	}
	if expect != "" {
		details[circulation.KeyExpectedMethod] = expect
	}
	payload := map[string]any{
		circulation.KeyOK:     false,
		circulation.KeyReason: reason,
		circulation.KeyStatus: status,
		circulation.KeyDetail: details,
	}
	writeJSON(w, status, payload)
}

// subtleStringNe
//
// Functional role (Brique DSL):
// - compare two strings in constant-time style and report non-equality.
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
// - none.
//
// Inputs:
//
// - a, b string.
//
//
// Outputs:
//
// - returns bool.
//
//
// Contract:
// - Length mismatch returns `true` immediately; equal-length strings are compared bytewise without early exit.
//

func subtleStringNe(a, b string) bool {
	if len(a) != len(b) {
		return true
	}
	var out byte
	for i := 0; i < len(a); i++ {
		out |= a[i] ^ b[i]
	}
	return out != 0
}

// traceLease
//
// Functional role (Brique DSL):
// - enrich lease trace details and emit one Matter trace event through junction tracing.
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
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - trace.ts via `junction.TraceEmit`.
//   - trace.tracekind via `junction.TraceEmit`.
//   - trace.family via `junction.TraceEmit`.
//   - trace.intentionid via `junction.TraceEmit`.
//   - trace.msgkind via `junction.TraceEmit`.
//   - trace.usertext via `junction.TraceEmit`.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - kind, ts, and trace when forwarding the lease trace through junction tracing.
// - On error:
//   - none.
//
// State/Storage Effects:
// - enriches the details map and emits one trace event through junction tracing.
//
// Inputs:
//
// - traceKind string, intentionID string, lz *lease, details map[string]any.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - No-op when MatterLoop frame is unavailable; missing lease fields are filled into `details` only when absent.
//

func (g *HTTPSubstanceGetter) traceLease(traceKind string, intentionID string, lz *lease, details map[string]any) {
	owner := g.ownerOf(lz)
	if owner == nil || owner.frame == nil {
		return
	}
	if details == nil {
		details = map[string]any{}
	}
	if lz != nil {
		if _, ok := details[circulation.KeyRID]; !ok && lz.rid != "" {
			details[circulation.KeyRID] = lz.rid
		}
		if _, ok := details[circulation.KeyMatterID]; !ok && lz.matter != "" {
			details[circulation.KeyMatterID] = lz.matter
		}
		if _, ok := details[circulation.KeyRevision]; !ok && lz.rev != 0 {
			details[circulation.KeyRevision] = lz.rev
		}
		if _, ok := details[circulation.KeyMode]; !ok && lz.mode != "" {
			details[circulation.KeyMode] = string(lz.mode)
		}
	}

	b, _ := json.Marshal(details)
	tw := circulation.TraceWire{
		TraceKind:   traceKind,
		Family:      circulation.ValueOriginMatter,
		IntentionId: intentionID,
		MsgKind:     "substance_http",
		ReasonCode:  "",
		UserText:    string(b),
	}
	junction.TraceEmit(owner.frame, tw)
}
