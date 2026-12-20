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

// matter/matter_write.go
//
// Write family:
// - Meaning (matter.json) is writable for ALL substance modes via MatterLoop (policy-gated).
// - Payload (data.bin) is writable ONLY when substance_mode == "brique".
// - Atomic commit boundary (double rename) when payload is involved:
//   1) data.bin.tmp -> data.bin (if written)
//   2) matter.json<tmpSuffix> -> matter.json
//   3) rewrite mat_struct_cfg.json under catalogMu
//
// IMPORTANT:
// - This file intentionally keeps patch semantics minimal.
// - No schema validation, no deep semantic enforcement.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

var errWriteLeaseStale = errors.New("write lease revision mismatch")

// capMatterWrite
//
// External interaction contract source of truth:
// - engine/matter/capacity/matter.write.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *MatterLoop) capMatterWrite(msg circulation.Message) {
	if msg.Kind != circulation.ValueKindIntention {
		return
	}
	in := msg.Intention
	if l.refuseWhenDiskLow(in) || l.refuseWhenHeavyBudgetExceeded(in) {
		return
	}
	w := &matterWrite{l: l, in: in}
	if !w.parseRequest() {
		return
	}
	// Serialize preparation against direct writes and lease finalization. An HTTP
	// lease releases this lock as soon as its unique staging files are registered.
	mu := l.lockFor(matterLockKey(w.matterID))
	if mu == nil {
		w.fail(circulation.ValueCodeInternal, map[string]any{circulation.KeyReason: circulation.ValueReasonAlgoFailure}, "missing matter lock")
		return
	}
	mu.Lock()
	defer mu.Unlock()

	if !w.loadCurrent() || !w.applyPatches() || !w.readInlinePayload() || !w.prepareStaging() || !w.stageDescriptor() {
		return
	}
	if w.openHTTP {
		w.openUploadLease()
		return
	}
	w.commitInline()
}

// matterWrite is one matter.write call: the request, the Matter as it is under
// the per-Matter lock, and what is staged for the commit.
type matterWrite struct {
	l  *MatterLoop
	in circulation.Intention

	params         map[string]any
	matterID       string
	meaning        any
	functional     any
	brique         any
	semantic       any
	data           any
	hasMeaning     bool
	hasFunctional  bool
	hasBrique      bool
	hasSemantic    bool
	hasData        bool
	openHTTP       bool
	expectedSHA256 string

	entry         CatalogEntry
	mode          string
	current       map[string]any
	next          map[string]any
	currentRev    int64
	revisionFloor int64
	payload       []byte

	root         string
	subExt       string
	finalPayload string
	tmpPayload   string
	finalMatter  string
	tmpMatter    string
	stagedRev    int64
	stagedBytes  []byte
}

func (w *matterWrite) fail(code string, details map[string]any, message string) bool {
	w.l.emitResponseError(errorResp(w.in, code, details, message))
	return false
}

func (w *matterWrite) details(reason string) map[string]any {
	return map[string]any{circulation.KeyReason: reason, circulation.KeyMatterID: w.matterID}
}

func (w *matterWrite) detailsWithError(reason string, err error) map[string]any {
	d := w.details(reason)
	d[circulation.KeyErrorText] = err.Error()
	return d
}

// parseRequest reads matter_id, the requested updates and the upload options.
func (w *matterWrite) parseRequest() bool {
	params := w.in.Params
	if params == nil {
		params = map[string]any{}
	}
	w.params = params
	matterID, ok := params[circulation.KeyMatterID].(string)
	w.matterID = strings.TrimSpace(matterID)
	if !ok || w.matterID == "" {
		return w.fail(circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonMissingMatterID}, "matter_id is required")
	}
	w.meaning, w.hasMeaning = params[circulation.KeyMeaning]
	w.functional, w.hasFunctional = params[circulation.KeyFunctional]
	w.brique, w.hasBrique = params[circulation.KeyBrique]
	w.semantic, w.hasSemantic = params[circulation.KeySemanticPatch]
	w.data, w.hasData = params[circulation.KeyData]

	// If true, requester wants an HTTP PUT handle to upload bytes (brique-mode only).
	w.openHTTP = httpDataRequested(params[circulation.KeyHTTPData])
	if w.openHTTP && w.hasData {
		return w.fail(circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidRequest}, "data and http_data=true are mutually exclusive")
	}
	expectedSHA256, shaErr := optionalExpectedSHA256(params)
	if shaErr != nil || (!w.openHTTP && expectedSHA256 != "") {
		return w.fail(circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidRequest}, "expected_sha256 requires http_data=true and a hexadecimal SHA-256 digest")
	}
	w.expectedSHA256 = expectedSHA256
	if !w.hasMeaning && !w.hasFunctional && !w.hasBrique && !w.hasSemantic && !w.hasData && !w.openHTTP {
		return w.fail(circulation.ValueCodeRefused, w.details(circulation.ValueReasonNoOpWrite),
			"no meaning functional brique or data update provided")
	}
	return true
}

// httpDataRequested reads http_data: a boolean, "true" or "1", or a non-zero number.
func httpDataRequested(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(strings.TrimSpace(t), "true") || strings.TrimSpace(t) == "1"
	case float64:
		return t != 0
	case json.Number:
		n, err := t.Int64()
		return err == nil && n != 0
	}
	return false
}

// loadCurrent reads, under the per-Matter lock, the catalogue entry and the
// descriptor, resolves the current revision and checks expected_revision. The
// check happens under the lock so two writers using the same revision cannot
// both commit.
func (w *matterWrite) loadCurrent() bool {
	l := w.l
	entry, ok := l.catalogGetMatter(w.matterID)
	if !ok {
		return w.fail(circulation.ValueCodeRefused, w.details(circulation.ValueReasonMatterNotInCatalog),
			"matter is not present in runtime catalog")
	}
	w.entry = entry
	w.mode = catalogSubstanceMode(entry)
	if w.mode == "" {
		w.mode = circulation.ValueModeBrique
	}
	if (w.hasData || w.openHTTP) && w.mode != circulation.ValueModeBrique {
		d := w.details(circulation.ValueReasonDataNotWritableInMode)
		d[circulation.KeySubstanceMode] = w.mode
		return w.fail(circulation.ValueCodeRefused, d, "payload is not writable outside brique mode")
	}
	matterPath, ok := l.matterJSONPath(w.matterID)
	if !ok {
		return w.fail(circulation.ValueCodeInternal, w.details(circulation.ValueReasonMissingContextFrame), "missing context dir")
	}
	current, err := readJSONMapFile(matterPath)
	if err != nil {
		return w.fail(circulation.ValueCodeInternal, w.details(circulation.ValueReasonFilesystemError),
			fmt.Sprintf("failed to read matter.json: %v", err))
	}
	w.current = current

	// The runtime catalogue is the concurrency authority; the descriptor is the
	// fallback for legacy entries whose catalogue revision is absent.
	descriptorRev := int64(0)
	if currentBrique, _ := current[circulation.KeyBrique].(map[string]any); currentBrique != nil {
		descriptorRev = shared.AnyToInt64(currentBrique[circulation.KeyRevision])
	}
	w.currentRev = shared.AnyToInt64(entry.Brique[circulation.KeyRevision])
	if w.currentRev <= 0 {
		w.currentRev = descriptorRev
	}
	// Progress beyond both representations. This also protects against a stale
	// or numerically rounded descriptor/catalogue projection.
	w.revisionFloor = max(w.currentRev, descriptorRev)

	expectedRev, supplied, guardErr := parseExpectedRevisionGuard(w.params)
	if guardErr != nil {
		return w.fail(circulation.ValueCodeInvalid, w.details(circulation.ValueReasonInvalidRequest), guardErr.Error())
	}
	if supplied && expectedRev != w.currentRev {
		d := w.details(circulation.ValueReasonRevisionMismatch)
		d[circulation.KeyExpectedRevision] = expectedRev
		d[circulation.KeyCurrentRevision] = w.currentRev
		return w.fail(circulation.ValueCodeRefused, d, "revision mismatch")
	}
	return true
}

// applyPatches merges the meaning, functional and brique patches, applies the
// semantic patch, and restores the engine-owned fields.
func (w *matterWrite) applyPatches() bool {
	w.next = shared.DeepCloneMap(w.current)
	currentEngineBrique, _ := w.current[circulation.KeyBrique].(map[string]any)
	merge := func(has bool, patch any, section, name string) bool {
		if !has {
			return true
		}
		patchMap, ok := patch.(map[string]any)
		if !ok || patchMap == nil {
			return w.fail(circulation.ValueCodeInvalid, w.details(circulation.ValueReasonInvalidPatch), name+" patch must be an object")
		}
		dst := w.next
		if section != "" {
			dst, _ = w.next[section].(map[string]any)
			if dst == nil {
				dst = map[string]any{}
				w.next[section] = dst
			}
		}
		mergeMapRecursive(dst, patchMap)
		return true
	}
	if !merge(w.hasMeaning, w.meaning, "", "meaning") ||
		!merge(w.hasFunctional, w.functional, circulation.KeyFunctional, "functional") ||
		!merge(w.hasBrique, w.brique, circulation.KeyBrique, "brique") {
		return false
	}
	if w.hasSemantic {
		if err := applySemanticPatch(w.next, w.semantic); err != nil {
			return w.fail(circulation.ValueCodeInvalid, w.detailsWithError(circulation.ValueReasonInvalidPatch, err), "semantic_patch invalid")
		}
	}
	// Revision and committed substance counters are engine-owned. A metadata or
	// semantic patch may change framing, but it cannot forge commit state.
	if nextBrique, _ := w.next[circulation.KeyBrique].(map[string]any); nextBrique != nil {
		restoreEngineOwnedBriqueFields(nextBrique, currentEngineBrique)
	}
	return !w.l.refuseInvalidSubstanceFormat(w.in, w.next, w.matterID)
}

// readInlinePayload reads params.data: bytes, a string, or an object or array
// (compat) written as JSON. It is bounded by the inline limit and the byte budget.
func (w *matterWrite) readInlinePayload() bool {
	if !w.hasData {
		return true
	}
	switch t := w.data.(type) {
	case []byte:
		w.payload = t
	case string:
		w.payload = []byte(t)
	case map[string]any, []any:
		b, err := json.MarshalIndent(w.data, "", "  ")
		if err != nil {
			return w.fail(circulation.ValueCodeInvalid, w.details(circulation.ValueReasonInvalidPayload), "payload_update marshal failed")
		}
		w.payload = b
	default:
		d := w.details(circulation.ValueReasonInvalidPayload)
		d[circulation.KeyPayloadType] = fmt.Sprintf("%T", w.data)
		return w.fail(circulation.ValueCodeInvalid, d, "payload_update must be bytes, string, object, or array")
	}
	inlineLimit := w.l.matterInlineLimit()
	if int64(len(w.payload)) > inlineLimit {
		return w.fail(circulation.ValueCodeRefused,
			map[string]any{circulation.KeyReason: circulation.ValueReasonPayloadTooLarge, circulation.KeySize: len(w.payload), "max_inline_bytes": inlineLimit},
			"inline substance exceeds the configured limit; use http_data=true")
	}
	return !w.l.refuseWhenByteBudgetExceeded(w.in, int64(len(w.payload)))
}

// prepareStaging ensures the Matter directory, refuses a recovery-pending
// Matter, names the staged files and records the substance state.
func (w *matterWrite) prepareStaging() bool {
	l := w.l
	// Flat layout: the matter root is shared by all matter ids.
	w.root = filepath.Join(l.frame.ContextDir, matterDirName)
	if err := os.MkdirAll(w.root, 0o755); err != nil {
		return w.fail(circulation.ValueCodeInternal, w.details(circulation.ValueReasonFilesystemError),
			fmt.Sprintf("failed to ensure matter dir: %v", err))
	}
	if pending, pendingErr := pendingMatterTransaction(w.root, w.matterID); pendingErr != nil || pending {
		d := w.details(circulation.ValueReasonRecoveryPending)
		if pendingErr != nil {
			d[circulation.KeyErrorText] = pendingErr.Error()
		}
		return w.fail(circulation.ValueCodeInternal, d, "matter has a recovery-pending transaction; restart is required")
	}
	// The payload extension comes from the post-patch document, so a
	// functional.format change applied in this same write takes effect at once.
	_, w.subExt = briqueSubstanceSpec(w.next)
	w.finalPayload = filepath.Join(w.root, w.matterID+"."+w.subExt)
	w.tmpPayload = w.finalPayload + tmpSuffix
	w.finalMatter = filepath.Join(w.root, w.matterID+matterDescriptorSuffix)
	w.tmpMatter = w.finalMatter + tmpSuffix

	framing, err := matterSubstanceFraming(w.next)
	if err != nil {
		return w.fail(circulation.ValueCodeInvalid, w.detailsWithError(circulation.ValueReasonInvalidPayload, err), "invalid substance framing")
	}
	if w.mode == circulation.ValueModeBrique && !w.openHTTP {
		var state substanceState
		if w.hasData {
			state, err = stateForPayload(w.payload, framing)
		} else {
			state, err = stateForPayloadFile(w.finalPayload, framing)
		}
		if err != nil {
			return w.fail(circulation.ValueCodeInvalid, w.detailsWithError(circulation.ValueReasonInvalidPayload, err), "invalid line-framed substance")
		}
		setMatterSubstanceState(w.next, state)
	}
	return true
}

// stageDescriptor stamps the next revision into the descriptor before the
// commit (the revision is part of the commit boundary: a failed commit does not
// expose it). An inline write stages the descriptor file; an upload hands the
// bytes to its lease.
func (w *matterWrite) stageDescriptor() bool {
	rev, err := nextRevision(w.revisionFloor)
	if err != nil {
		return w.fail(circulation.ValueCodeInternal, w.detailsWithError(circulation.ValueReasonAlgoFailure, err),
			"failed to generate a strictly increasing revision")
	}
	w.stagedRev = rev
	setBriqueRev(w.next, rev)
	b, err := json.MarshalIndent(w.next, "", "  ")
	if err != nil {
		return w.fail(circulation.ValueCodeInternal, w.details(circulation.ValueReasonJSONInvalid), "failed to marshal updated matter.json")
	}
	w.stagedBytes = b
	if !w.openHTTP {
		if err := os.WriteFile(w.tmpMatter, b, 0o644); err != nil {
			return w.fail(circulation.ValueCodeInternal, w.details(circulation.ValueReasonFilesystemError),
				fmt.Sprintf("failed to write matter.json%s: %v", tmpSuffix, err))
		}
	}
	return true
}

// briqueSection returns the brique section of the new descriptor, created when
// absent (the catalogue projection is always a map).
func (w *matterWrite) briqueSection() map[string]any {
	section, _ := w.next[circulation.KeyBrique].(map[string]any)
	if section == nil {
		section = map[string]any{}
		w.next[circulation.KeyBrique] = section
	}
	return section
}

func (w *matterWrite) sourceIntentionID() string {
	if w.in.Correlation != nil {
		return w.in.Correlation.RootIntentionID
	}
	return ""
}

// openUploadLease answers an upload request (brique mode only) with a write
// lease. The upload uses lease-unique temporary files without holding a Matter
// handler or lock; finalizeWriteLeaseAfterUpload takes the per-Matter lock,
// rechecks the revision bound here, then commits payload and descriptor.
func (w *matterWrite) openUploadLease() {
	l := w.l
	if l.subHTTP == nil {
		w.fail(circulation.ValueCodeInternal, w.details(circulation.ValueReasonAlgoFailure), "substance http getter not available")
		return
	}
	h, err := l.subHTTP.OpenWriteLeaseFor(l, l.frame.ContextDir, w.matterID, w.subExt,
		w.currentRev, // the deferred commit is bound to the exact revision observed under the lock
		w.sourceIntentionID(), w.briqueSection(), w.stagedBytes, 0, w.expectedSHA256)
	if err != nil {
		d := w.details(circulation.ValueReasonIOFailure)
		d[circulation.KeyError] = err.Error()
		w.fail(circulation.ValueCodeInternal, d, "failed to open write lease")
		return
	}
	if failure := l.bindLeaseToCallerResult(h.RID, w.in, "write"); failure != leaseBindOK {
		if failure == leaseBindQuota {
			w.fail(circulation.ValueCodeRefused, map[string]any{circulation.KeyReason: circulation.ValueReasonQuotaReached}, "lease quota reached")
			return
		}
		w.fail(circulation.ValueCodeUnavailable,
			circulation.ReasonDetails(circulation.ValueReasonLeaseUnbound, circulation.ValueOutcomeNotRun), "lease authorization unavailable")
		return
	}
	l.emitResponseOK(w.in, map[string]any{
		circulation.KeyOK:       true,
		circulation.KeyMatterID: w.matterID,
		circulation.KeyHTTPData: h,
	})
}

// commitInline stages the payload, then commits payload and descriptor through
// the recoverable per-Matter transaction journal: an interrupted multi-file
// replacement is rolled forward when the Matter loop starts again.
func (w *matterWrite) commitInline() {
	l := w.l
	if w.hasData {
		if err := os.WriteFile(w.tmpPayload, w.payload, 0o644); err != nil {
			w.fail(circulation.ValueCodeInternal, w.details(circulation.ValueReasonFilesystemError),
				fmt.Sprintf("failed to write payload tmp: %v", err))
			return
		}
	}
	sourceIntentionID := w.sourceIntentionID()
	var eventMarker *matterEventMarker
	if w.mode == circulation.ValueModeBrique {
		var err error
		eventMarker, err = l.prepareMatterEventMarker(w.matterID, w.stagedRev, false, matterWrittenEventParams(w.matterID, w.stagedRev, sourceIntentionID))
		if err != nil {
			w.fail(circulation.ValueCodeInternal,
				map[string]any{circulation.KeyReason: circulation.ValueReasonIOFailure, circulation.KeyErrorText: err.Error()}, "failed to stage durable matter event")
			return
		}
	}
	steps := make([]matterTransactionStep, 0, 2)
	if w.hasData {
		steps = append(steps, matterTransactionStep{Temporary: filepath.Base(w.tmpPayload), Final: filepath.Base(w.finalPayload)})
	}
	steps = append(steps, matterTransactionStep{Temporary: filepath.Base(w.tmpMatter), Final: filepath.Base(w.finalMatter)})
	if err := commitMatterTransaction(w.root, w.matterID, circulation.ValueOpWrite, steps); err != nil {
		if _, journalErr := os.Stat(matterTransactionPath(w.root, w.matterID)); os.IsNotExist(journalErr) {
			l.abandonMatterEventMarker(eventMarker)
		}
		w.fail(circulation.ValueCodeInternal, w.details(circulation.ValueReasonFilesystemError),
			fmt.Sprintf("failed to commit matter transaction: %v", err))
		return
	}

	l.catalogSetMatter(w.matterID, CatalogEntry{Brique: w.briqueSection()})
	l.emitResponseOK(w.in, map[string]any{
		circulation.KeyOK:       true,
		circulation.KeyMatterID: w.matterID,
		circulation.KeyRevision: w.stagedRev,
	})
	// Notify subscribers (brique mode only). Wrapper-mode notifications live in the wrapper.
	if w.mode == circulation.ValueModeBrique {
		_ = l.completeMatterEventMarker(eventMarker)
		l.notifyBriqueMatterWritten(w.matterID, w.stagedRev, sourceIntentionID)
	}
}

func parsePositiveRevision(v any) (int64, bool) {
	var revision int64
	switch typed := v.(type) {
	case int64:
		revision = typed
	case int:
		revision = int64(typed)
	case float64:
		const maxSafeInteger = float64(1<<53 - 1)
		if math.IsNaN(typed) || math.IsInf(typed, 0) || typed != math.Trunc(typed) || typed > maxSafeInteger {
			return 0, false
		}
		revision = int64(typed)
	case json.Number:
		parsed, err := typed.Int64()
		if err != nil {
			return 0, false
		}
		revision = parsed
	case string:
		parsed, err := strconv.ParseInt(strings.TrimSpace(typed), 10, 64)
		if err != nil {
			return 0, false
		}
		revision = parsed
	default:
		return 0, false
	}
	return revision, revision > 0
}

func parseExpectedRevisionGuard(params map[string]any) (int64, bool, error) {
	aliases := []string{
		circulation.KeyExpectedRevision,
		circulation.KeyLegacyExpRev,
		circulation.KeyExpRev,
	}

	var (
		revision int64
		supplied bool
	)
	for _, key := range aliases {
		raw, ok := params[key]
		if !ok {
			continue
		}
		parsed, valid := parsePositiveRevision(raw)
		if !valid {
			return 0, true, fmt.Errorf("%s must be a positive integer or base-10 integer string", key)
		}
		if supplied && parsed != revision {
			return 0, true, fmt.Errorf("conflicting revision guards")
		}
		revision = parsed
		supplied = true
	}
	return revision, supplied, nil
}

// finalizeWriteLeaseAfterUpload
//
// Functional role (Brique DSL):
// - >sequence:
//   - validate write lease shape and bound matter identifiers
//   - re-check expected revision against current catalog state
//   - commit uploaded temporary payload into final `data.bin`
//   - commit staged `matter.json` when present
//   - update runtime catalog from lease brique projection
//   - notify brique subscribers and return final revision plus optional warning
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
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Trace:
// - Valid:
//   - trace fields may be emitted indirectly via `notifyBriqueMatterWritten`.
// - On error:
//   - none directly from this function.
//
// Produced Outbound Message:
// - Valid:
//   - outbound event intentions may be emitted indirectly by `notifyBriqueMatterWritten`.
// - On error:
//   - none directly from this function.
//
// State/Storage Effects:
// - validates the lease against current catalog state.
// - atomically replaces uploaded payload and staged `matter.json` files.
// - updates the in-memory matter catalog.
//
// Inputs:
//
// - receiver `l *MatterLoop`.
// - lz *lease, nBytes int64.
//
//
// Outputs:
//
// - returns (int64, string, error).
//
//
// Contract:
// - Payload commit happens before metadata commit, matching the write-path control-plane boundary.
//

func (l *MatterLoop) finalizeWriteLeaseAfterUpload(lz *lease, nBytes int64) (int64, string, error) {
	if lz == nil {
		return 0, "", fmt.Errorf("finalize: nil lease")
	}
	if lz.mode != leaseWrite {
		return 0, "", fmt.Errorf("finalize: not a write lease")
	}
	matterID := strings.TrimSpace(lz.matter)
	if matterID == "" {
		return 0, "", fmt.Errorf("finalize: empty matter_id")
	}
	if strings.TrimSpace(lz.matterRoot) == "" {
		return 0, "", fmt.Errorf("finalize: missing matterRoot")
	}
	if strings.TrimSpace(lz.tmpSubstancePath) == "" || strings.TrimSpace(lz.substancePath) == "" {
		return 0, "", fmt.Errorf("finalize: missing substance paths")
	}
	if strings.TrimSpace(lz.tmpMatterPath) == "" {
		return 0, "", fmt.Errorf("finalize: missing staged matter path")
	}

	if !l.subHTTP.chargeLeaseBytes(lz, nBytes) {
		return 0, "", fmt.Errorf("finalize: byte budget of the caller is spent")
	}
	mu := l.lockFor(matterLockKey(matterID))
	if mu == nil {
		return 0, "", fmt.Errorf("finalize: missing matter lock")
	}
	mu.Lock()
	defer mu.Unlock()

	// Strict TOCTOU: re-check rev still matches catalog before commit boundary.
	entry, ok := l.catalogGetMatter(matterID)
	if !ok || entry.Brique == nil {
		return 0, "", fmt.Errorf("finalize: matter not in catalog: %s", matterID)
	}
	curRev := shared.AnyToInt64(entry.Brique[circulation.KeyRevision])
	if curRev != lz.rev {
		return 0, "", fmt.Errorf("%w: expected %d, got %d", errWriteLeaseStale, lz.rev, curRev)
	}
	if pending, pendingErr := pendingMatterTransaction(lz.matterRoot, matterID); pendingErr != nil || pending {
		return 0, "", fmt.Errorf("recovery_pending: matter has an unfinished transaction")
	}

	// Best-effort sanity: tmp file exists (and size hint check if provided).
	if st, err := os.Stat(lz.tmpSubstancePath); err != nil {
		return 0, "", fmt.Errorf("finalize: tmp substance missing: %w", err)
	} else if st != nil && nBytes >= 0 && st.Size() != nBytes {
		// non-fatal
	}

	// Complete the engine-owned committed substance projection only after the
	// upload has finished, because its size and LF framing are unknown when the
	// lease is opened.
	stagedDoc, err := readJSONMapFile(lz.tmpMatterPath)
	if err != nil {
		return 0, "", fmt.Errorf("finalize: read staged matter failed: %w", err)
	}
	framing, err := matterSubstanceFraming(stagedDoc)
	if err != nil {
		return 0, "", fmt.Errorf("finalize: invalid framing: %w", err)
	}
	state, err := stateForPayloadFile(lz.tmpSubstancePath, framing)
	if err != nil {
		return 0, "", fmt.Errorf("finalize: invalid uploaded substance: %w", err)
	}
	if nBytes >= 0 && state.Bytes != nBytes {
		return 0, "", fmt.Errorf("finalize: uploaded size mismatch: expected %d, got %d", nBytes, state.Bytes)
	}
	lz.newBrique = setMatterSubstanceState(stagedDoc, state)
	if revision := shared.AnyToInt64(lz.newBrique[circulation.KeyRevision]); revision > 0 {
		lz.newBrique[circulation.KeyRevision] = revision
	}
	stagedBytes, err := json.MarshalIndent(stagedDoc, "", "  ")
	if err != nil {
		return 0, "", fmt.Errorf("finalize: marshal staged matter failed: %w", err)
	}
	if err := os.WriteFile(lz.tmpMatterPath, stagedBytes, 0o644); err != nil {
		return 0, "", fmt.Errorf("finalize: update staged matter failed: %w", err)
	}
	newRev := shared.AnyToInt64(lz.newBrique[circulation.KeyRevision])
	eventMarker, err := l.prepareMatterEventMarker(matterID, newRev, false, matterWrittenEventParams(matterID, newRev, lz.srcIntentionID))
	if err != nil {
		return 0, "", fmt.Errorf("finalize: stage durable event: %w", err)
	}

	// Commit payload and descriptor under a recoverable roll-forward journal.
	// Flat layout: matterRoot is shared by all matter ids, so the filename MUST be
	// prefixed by matterID here, otherwise concurrent writes to different matters
	// would race on a single shared descriptor file.
	finalMatter := filepath.Join(lz.matterRoot, matterID+matterDescriptorSuffix)
	steps := []matterTransactionStep{
		{Temporary: filepath.Base(lz.tmpSubstancePath), Final: filepath.Base(lz.substancePath)},
		{Temporary: filepath.Base(lz.tmpMatterPath), Final: filepath.Base(finalMatter)},
	}
	if err := commitMatterTransaction(lz.matterRoot, matterID, circulation.ValueOpWrite, steps); err != nil {
		if _, journalErr := os.Stat(matterTransactionPath(lz.matterRoot, matterID)); os.IsNotExist(journalErr) {
			l.abandonMatterEventMarker(eventMarker)
		}
		return 0, "", fmt.Errorf("finalize: transaction commit failed: %w", err)
	}

	// 3) Update runtime catalog rev + persist.
	// Keep catalogMu short (in-memory only), then persist without holding the write lock.
	syn := lz.newBrique
	if syn == nil {
		syn = map[string]any{}
		lz.newBrique = syn
	}

	l.catalogSetMatter(matterID, CatalogEntry{Brique: syn})

	ctxDir, ok := l.contextDir()
	if !ok || strings.TrimSpace(ctxDir) == "" {
		// Disk commit succeeded, catalog persist unavailable => warn but succeed.
		return newRev, "catalog_ctxdir_missing", nil
	}

	// Notify subscribers (brique-mode only). Wrapper-mode notifications live in wrapper.
	_ = l.completeMatterEventMarker(eventMarker)
	l.notifyBriqueMatterWritten(matterID, newRev, lz.srcIntentionID)

	return newRev, "", nil
}

// capStructurePatch
//
// External interaction contract source of truth:
// - engine/matter/capacity/structure.patch.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *MatterLoop) capStructurePatch(msg circulation.Message) {
	if msg.Kind != circulation.ValueKindIntention {
		return
	}
	in := msg.Intention

	// ---- structure id ----
	sid := readStringParam(in.Params, circulation.KeyStructureID)
	if sid == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonMissingStructureID},
			"structure_id is required"))
		return
	}

	// ---- catalog strictness + kind check ----
	e, ok := l.catalogGetStructure(sid)
	if !ok {
		l.emitResponseError(errorResp(in, circulation.ValueCodeRefused,
			map[string]any{circulation.KeyReason: circulation.ValueReasonUnknownStructure, circulation.KeyStructureID: sid},
			"structure is not present in runtime catalog"))
		return
	}
	kind := ""
	if e.Brique != nil {
		if k, _ := e.Brique[circulation.KeyKind].(string); strings.TrimSpace(k) != "" {
			kind = strings.TrimSpace(k)
		}
	}
	if strings.ToLower(kind) != circulation.ValueEntryKindStructure {
		l.emitResponseError(errorResp(in, circulation.ValueCodeRefused,
			map[string]any{
				circulation.KeyReason:       circulation.ValueReasonWrongKind,
				circulation.KeyStructureID:  sid,
				circulation.KeyCatalogKind:  kind,
				circulation.KeyExpectedKind: circulation.ValueEntryKindStructure,
			},
			"catalog entry is not a structure"))
		return
	}

	// Parse the canonical guard and its two legacy aliases before doing any
	// mutation work. Conflicting aliases are malformed rather than silently
	// selecting one spelling.
	expectedRev, guardSupplied, guardErr := parseExpectedRevisionGuard(in.Params)
	if guardErr != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{
				circulation.KeyReason:      circulation.ValueReasonInvalidRequest,
				circulation.KeyStructureID: sid,
			},
			guardErr.Error()))
		return
	}

	// ---- patches ----
	rawPatches := any(nil)
	if in.Params != nil {
		rawPatches = in.Params[circulation.KeyPatches]
	}
	patches, patchesOK := rawPatches.([]any)
	semanticPatch := any(nil)
	hasSemanticPatch := false
	if in.Params != nil {
		semanticPatch, hasSemanticPatch = in.Params[circulation.KeySemanticPatch]
	}
	if rawPatches != nil && !patchesOK {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidPayload},
			"patches must be an array"))
		return
	}
	if (!patchesOK || len(patches) == 0) && !hasSemanticPatch {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidPayload},
			"patches must be a non-empty array or semantic_patch must be provided"))
		return
	}

	// ---- lock structure ----
	mu := l.lockFor(structureLockKey(sid)) // reuse lock map; later split matter vs structure locks
	if mu == nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInternal,
			map[string]any{circulation.KeyReason: circulation.ValueReasonAlgoFailure},
			"missing structure lock"))
		return
	}
	mu.Lock()
	defer mu.Unlock()

	// Compare only after acquiring the per-structure lock. A supplied guard is
	// strict even when the current revision is absent or zero.
	if guardSupplied {
		currentRev := int64(0)
		if latest, ok := l.catalogGetStructure(sid); ok && latest.Brique != nil {
			currentRev = shared.AnyToInt64(latest.Brique[circulation.KeyRevision])
		}
		if expectedRev != currentRev {
			l.emitResponseError(errorResp(in, circulation.ValueCodeRefused,
				map[string]any{
					circulation.KeyReason:           circulation.ValueReasonRevisionMismatch,
					circulation.KeyStructureID:      sid,
					circulation.KeyExpectedRevision: expectedRev,
					circulation.KeyCurrentRevision:  currentRev,
				},
				"revision mismatch"))
			return
		}
	}

	// ---- load structure json ----
	path := filepath.Join(l.frame.ContextDir, structureDirName, sid+".json")
	b, err := os.ReadFile(path)
	if err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInternal,
			map[string]any{circulation.KeyReason: circulation.ValueReasonIOFailure, circulation.KeyStructureID: sid, circulation.KeyErrorText: err.Error()},
			"failed to read structure file"))
		return
	}

	var doc map[string]any
	if err := shared.DecodeJSONUseNumber(b, &doc); err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidPayload, circulation.KeyStructureID: sid, circulation.KeyErrorText: err.Error()},
			"structure file is invalid JSON"))
		return
	}

	// ---- apply patches ----
	legacyOperations := make([]any, 0, len(patches))
	for i, it := range patches {
		pm, ok := it.(map[string]any)
		if !ok || pm == nil {
			l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
				map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidPayload, "index": i},
				"patch item must be an object"))
			return
		}

		pth, ok := pm["path"]
		if !ok || pth == nil {
			l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
				map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidPayload, "index": i},
				"patch.path must be a non-empty array of string keys and integer indexes"))
			return
		}
		val, ok := pm["value"]
		if !ok {
			l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
				map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidPayload, "index": i},
				"patch.value is required"))
			return
		}

		legacyOperations = append(legacyOperations, map[string]any{"op": "set", "path": pth, "value": val})
	}
	if len(legacyOperations) > 0 {
		if err := applySemanticPatch(doc, map[string]any{"operations": legacyOperations}); err != nil {
			l.emitResponseError(errorResp(in, circulation.ValueCodeRefused,
				map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidPath, circulation.KeyErrorText: err.Error()},
				"patch path invalid"))
			return
		}
	}
	if hasSemanticPatch {
		if err := applySemanticPatch(doc, semanticPatch); err != nil {
			l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
				map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidPatch, circulation.KeyStructureID: sid, circulation.KeyErrorText: err.Error()},
				"semantic_patch invalid"))
			return
		}
	}

	// ---- bump rev in brique (structure doc + catalog projection) ----
	curRev := int64(0)
	if eLatest, ok := l.catalogGetStructure(sid); ok && eLatest.Brique != nil {
		curRev = shared.AnyToInt64(eLatest.Brique[circulation.KeyRevision])
	}
	if curRev == 0 {
		if synDoc, _ := doc[circulation.KeyBrique].(map[string]any); synDoc != nil {
			curRev = shared.AnyToInt64(synDoc[circulation.KeyRevision])
		}
	}
	newRev := revNow()
	if curRev > 0 {
		newRev = curRev + 1
	}
	setBriqueRev(doc, newRev)

	// ---- commit atomic ----
	tmp := path + tmpSuffix
	outBytes, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidPayload, circulation.KeyErrorText: err.Error()},
			"patched structure is not JSON-marshalable"))
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInternal,
			map[string]any{circulation.KeyReason: circulation.ValueReasonIOFailure, circulation.KeyErrorText: err.Error()},
			"failed to ensure structure dir"))
		return
	}
	if err := os.WriteFile(tmp, outBytes, 0o644); err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInternal,
			map[string]any{circulation.KeyReason: circulation.ValueReasonIOFailure, circulation.KeyErrorText: err.Error()},
			"failed to write structure tmp"))
		return
	}
	if err := publishMatterFile(tmp, path); err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInternal,
			map[string]any{circulation.KeyReason: circulation.ValueReasonIOFailure, circulation.KeyErrorText: err.Error()},
			"failed to commit structure file"))
		return
	}

	synAny, ok := doc[circulation.KeyBrique]
	synMap, _ := synAny.(map[string]any)
	if !ok || synMap == nil {
		// invariant runtime : catalog.Brique est toujours un map
		synMap = map[string]any{}
	}

	// ---- update catalog ----
	l.catalogSetStructure(sid, CatalogEntry{Brique: synMap})

	l.emitResponseOK(in, map[string]any{
		circulation.KeyOK:          true,
		circulation.KeyStructureID: sid,
		circulation.KeyRevision:    newRev,
	})
}

// catalogMode
//
// Functional role (Brique DSL):
// - extract normalized mode string from catalog brique projection.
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
//
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
//
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
//
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
//
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
//
// - e CatalogEntry.
//
// Outputs:
//
// - returns string.
//
// Contract:
// - Missing substance mode yields empty string.
func catalogSubstanceMode(e CatalogEntry) string {
	if e.Brique == nil {
		return ""
	}
	if s, ok := e.Brique[circulation.KeySubstanceMode].(string); ok {
		return strings.ToLower(strings.TrimSpace(s))
	}
	return ""
}

// readJSONMapFile
//
// Functional role (Brique DSL):
// - read JSON file and decode it into object map form.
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
// - reads and decodes one JSON file from disk.
//
// Inputs:
//
// - path string.
//
//
// Outputs:
//
// - returns (map[string]any, error).
//
//
// Contract:
// - Nil decoded object is normalized to empty map.
//

func readJSONMapFile(path string) (map[string]any, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := shared.DecodeJSONUseNumber(b, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// deepCloneMap
//
// Functional role (Brique DSL):
// - deep-clone map values recursively for maps and slices.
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
// - allocates recursively cloned map and slice structures.
//
// Inputs:
//
// - in map[string]any.
//
//
// Outputs:
//
// - returns map[string]any.
//
//
// Contract:
// - Nil input yields empty map.
//

// deepCloneSlice
//
// Functional role (Brique DSL):
// - deep-clone slice values recursively for nested maps and slices.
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
// - allocates recursively cloned map and slice structures.
//
// Inputs:
//
// - in []any.
//
//
// Outputs:
//
// - returns []any.
//
//
// Contract:
// - Preserves original item ordering.
//

// mergeMapRecursive
//
// Functional role (Brique DSL):
// - merge patch object recursively into destination map with overwrite semantics for non-map values.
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
// - mutates `dst` recursively in place.
//
// Inputs:
//
// - dst map[string]any, patch map[string]any.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Nil destination or patch is ignored.
//

func mergeMapRecursive(dst map[string]any, patch map[string]any) {
	if dst == nil || patch == nil {
		return
	}
	for k, pv := range patch {
		if pvMap, ok := pv.(map[string]any); ok && pvMap != nil {
			if dvMap, ok := dst[k].(map[string]any); ok && dvMap != nil {
				mergeMapRecursive(dvMap, pvMap)
				dst[k] = dvMap
			} else {
				dst[k] = shared.DeepCloneMap(pvMap)
			}
			continue
		}
		// overwrite
		dst[k] = pv
	}
}

// semanticPatchRootSections lists the only matter.json root keys semantic_patch
// may target. It exists to reject typos and business-data paths (e.g. a path
// meant for substance/data, which semantic_patch can never reach) up front
// with an explicit error, instead of silently growing an unrecognized root
// key that the rest of the engine never reads.
var semanticPatchRootSections = map[string]bool{
	circulation.KeyObjective:  true,
	circulation.KeySubjective: true,
	circulation.KeyFunctional: true,
	circulation.KeyBrique:     true,
}

func applySemanticPatch(doc map[string]any, raw any) error {
	patch, err := shared.ParseSemanticPatch(raw)
	if err != nil {
		return err
	}
	result, err := shared.ApplySemanticPatch(shared.NewSemanticPatchDocument(doc), patch, shared.SemanticPatchOptions{
		AllowedRoots:   semanticPatchRootSections,
		ProtectedRoots: semanticPatchRootSections,
		CreateObjects:  true,
	})
	if err != nil {
		return err
	}
	updated, ok := result.SemanticAny().(map[string]any)
	if !ok {
		return fmt.Errorf("semantic patch result root is not an object")
	}
	for key := range doc {
		delete(doc, key)
	}
	for key, value := range updated {
		doc[key] = value
	}
	return nil
}
