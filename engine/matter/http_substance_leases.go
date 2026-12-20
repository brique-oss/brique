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
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"brique_engine/engine/circulation"
)

func (g *HTTPSubstanceGetter) renewLease(lz *lease) bool {
	if g == nil || lz == nil {
		return false
	}
	now := g.currentTime()
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.leases[lz.rid] != lz {
		return false
	}
	maximum := lz.maxExpires
	if maximum.IsZero() {
		maxLife := g.leaseMaxLife
		if maxLife <= 0 {
			maxLife = defaultLeaseMaxLife
		}
		maximum = now.Add(maxLife)
		lz.maxExpires = maximum
	}
	if !now.Before(maximum) {
		return false
	}
	ttl := g.defaultTTL
	if ttl <= 0 {
		ttl = timeToLiveLease * time.Second
	}
	next := now.Add(ttl)
	if next.After(maximum) {
		next = maximum
	}
	lz.expires = next
	return true
}

// OpenReadLease
//
// Functional role (Brique DSL):
// - >sequence:
//   - validate matter id and running HTTP getter
//   - derive brique-mode substance file path for target matter
//   - mint read lease identifiers and expiry
//   - register lease in local registry
//   - emit lease-open trace
//   - return HTTP read handle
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
//   - handle fields in the returned `SubstanceHTTPHandle`.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - trace fields may be emitted indirectly by `traceLease`.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - kind, ts, and trace when forwarding the lease-open trace.
// - On error:
//   - none.
//
// State/Storage Effects:
// - registers one read lease in memory.
// - emits one lease-open trace.
//
// Inputs:
// - ctxDir string, matterID string, rev int64, ttl time.Duration, sizeHint int64.
//
//
// Outputs:
//
// - returns (SubstanceHTTPHandle, error).
//
//
// Contract:
// - Fails when getter is not started or `matterID` is empty; TTL defaults to getter TTL when non-positive.
// - Lease registration does not verify on-disk substance existence; serving-time checks enforce file availability.
//

func (g *HTTPSubstanceGetter) OpenReadLease(
	ctxDir string,
	matterID string,
	ext string,
	rev int64,
	ttl time.Duration,
	sizeHint int64,
) (SubstanceHTTPHandle, error) {
	handle, err := g.OpenReadRangeLeaseFor(g.ml, ctxDir, matterID, ext, rev, ttl, 0, sizeHint)
	if err == nil {
		g.mu.Lock()
		if lz := g.leases[handle.RID]; lz != nil {
			lz.readRanged = false
		}
		g.mu.Unlock()
	}
	return handle, err
}

func (g *HTTPSubstanceGetter) OpenReadRangeLease(
	ctxDir string,
	matterID string,
	ext string,
	rev int64,
	ttl time.Duration,
	offset int64,
	length int64,
) (SubstanceHTTPHandle, error) {
	return g.OpenReadRangeLeaseFor(g.ml, ctxDir, matterID, ext, rev, ttl, offset, length)
}

func (g *HTTPSubstanceGetter) OpenReadRangeLeaseFor(
	owner *MatterLoop,
	ctxDir string,
	matterID string,
	ext string,
	rev int64,
	ttl time.Duration,
	offset int64,
	length int64,
) (SubstanceHTTPHandle, error) {
	if matterID == "" {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenReadLease: empty matter_id")
	}
	if ttl <= 0 {
		ttl = g.defaultTTL
	}
	if g.BaseURL() == "" {
		return SubstanceHTTPHandle{}, fmt.Errorf("substance http not running")
	}

	if !validSubstanceFormat(ext) {
		return SubstanceHTTPHandle{}, fmt.Errorf("lease: invalid substance format %q", ext)
	}
	matterRoot := filepath.Join(ctxDir, matterDirName)
	subPath := filepath.Join(matterRoot, matterID+"."+ext)

	rid, err := randTok(18)
	if err != nil {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenReadLease: create resource id: %w", err)
	}
	tok, err := randTok(24)
	if err != nil {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenReadLease: create bearer token: %w", err)
	}
	expires, maxExpires := g.leaseTimes(ttl)
	lz := &lease{
		owner:         owner,
		rid:           rid,
		tok:           tok,
		mode:          leaseRead,
		matter:        matterID,
		rev:           rev,
		expires:       expires,
		maxExpires:    maxExpires,
		ctxDir:        ctxDir,
		matterRoot:    matterRoot,
		substancePath: subPath,
		readOffset:    offset,
		readLength:    length,
		readRanged:    true,
	}

	g.mu.Lock()
	g.leases[rid] = lz
	g.mu.Unlock()

	g.traceLease(circulation.ValueTraceLeaseOpen, "", lz, map[string]any{
		"mode":       "read",
		"expires_at": lz.expires.UnixNano(),
		"rev":        rev,
		"matter_id":  matterID,
	})

	h := SubstanceHTTPHandle{
		Kind:      "http",
		BaseURL:   g.BaseURL(),
		Path:      substancePathPrefix + rid,
		RID:       rid,
		Tok:       tok,
		ExpiresAt: lz.expires.UnixNano(),
		Rev:       rev,
		SizeHint:  length,
		Method:    "GET",
	}
	return h, nil
}

// OpenWriteLease
//
// Functional role (Brique DSL):
// - >sequence:
//   - validate matter id and running HTTP getter
//   - derive final and temporary brique-mode substance paths
//   - mint write lease identifiers and expiry
//   - bind write lease to expected revision, source intention, and new brique metadata
//   - register lease and emit lease-open trace
//   - return HTTP write handle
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
//   - handle fields in the returned `SubstanceHTTPHandle`.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - trace fields may be emitted indirectly by `traceLease`.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - kind, ts, and trace when forwarding the lease-open trace.
// - On error:
//   - none.
//
// State/Storage Effects:
// - stages a lease-unique matter descriptor file.
// - registers one write lease in memory.
// - emits one lease-open trace.
//
// Inputs:
// - ctxDir string, matterID string, expectedRev int64, srcIntentionID string,
//   newBrique map[string]any, stagedMatter []byte, ttl time.Duration.
//
//
// Outputs:
// - returns (SubstanceHTTPHandle, error).
//
//
// Contract:
// - Lease-owned temporary paths include the random RID and cannot collide with another lease.
// - Opening and streaming a lease does not hold the per-matter commit lock.
//

func (g *HTTPSubstanceGetter) OpenWriteLease(
	ctxDir string,
	matterID string,
	ext string,
	expectedRev int64,
	srcIntentionID string,
	newBrique map[string]any,
	stagedMatter []byte,
	ttl time.Duration,
) (SubstanceHTTPHandle, error) {
	return g.OpenWriteLeaseFor(g.ml, ctxDir, matterID, ext, expectedRev, srcIntentionID, newBrique, stagedMatter, ttl)
}

func (g *HTTPSubstanceGetter) OpenWriteLeaseFor(
	owner *MatterLoop,
	ctxDir string,
	matterID string,
	ext string,
	expectedRev int64,
	srcIntentionID string,
	newBrique map[string]any,
	stagedMatter []byte,
	ttl time.Duration,
	expectedSHA256 ...string,
) (SubstanceHTTPHandle, error) {
	if matterID == "" {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenWriteLease: empty matter_id")
	}
	if ttl <= 0 {
		ttl = g.defaultTTL
	}
	if g.BaseURL() == "" {
		return SubstanceHTTPHandle{}, fmt.Errorf("substance http not running")
	}

	rid, err := randTok(18)
	if err != nil {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenWriteLease: create resource id: %w", err)
	}
	tok, err := randTok(24)
	if err != nil {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenWriteLease: create bearer token: %w", err)
	}
	if !validSubstanceFormat(ext) {
		return SubstanceHTTPHandle{}, fmt.Errorf("lease: invalid substance format %q", ext)
	}
	matterRoot := filepath.Join(ctxDir, matterDirName)
	finalSub := filepath.Join(matterRoot, matterID+"."+ext)
	tmpSub := finalSub + "." + rid + tmpSuffix
	tmpMatter := filepath.Join(matterRoot, matterID+matterDescriptorSuffix+"."+rid+tmpSuffix)

	if len(stagedMatter) == 0 {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenWriteLease: empty staged matter descriptor")
	}
	expires, maxExpires := g.leaseTimes(ttl)
	lz := &lease{
		owner:            owner,
		rid:              rid,
		tok:              tok,
		mode:             leaseWrite,
		matter:           matterID,
		rev:              expectedRev,
		srcIntentionID:   srcIntentionID,
		newBrique:        newBrique,
		expires:          expires,
		maxExpires:       maxExpires,
		ctxDir:           ctxDir,
		matterRoot:       matterRoot,
		substancePath:    finalSub,
		tmpSubstancePath: tmpSub,
		tmpMatterPath:    tmpMatter,
		stagedMatter:     append([]byte(nil), stagedMatter...),
		expectedSHA256:   firstString(expectedSHA256),
	}

	g.mu.Lock()
	g.leases[rid] = lz
	g.mu.Unlock()

	g.traceLease(circulation.ValueTraceLeaseOpen, srcIntentionID, lz, map[string]any{
		"mode":        "write",
		"expires_at":  lz.expires.UnixNano(),
		"expectedRev": expectedRev,
		"matter_id":   matterID,
	})

	h := SubstanceHTTPHandle{
		Kind:      "http",
		BaseURL:   g.BaseURL(),
		Path:      substancePathPrefix + rid,
		RID:       rid,
		Tok:       tok,
		ExpiresAt: lz.expires.UnixNano(),
		Rev:       expectedRev,
		NewBrique: newBrique,
		Method:    "PUT",
	}
	return h, nil
}

func (g *HTTPSubstanceGetter) OpenAppendLease(
	ctxDir, matterID, ext string,
	expectedRev, baseBytes, baseLines int64,
	framing, srcIntentionID string,
	stagedMatter []byte,
	ttl time.Duration,
) (SubstanceHTTPHandle, error) {
	return g.OpenAppendLeaseFor(g.ml, ctxDir, matterID, ext, expectedRev, baseBytes, baseLines, framing, srcIntentionID, stagedMatter, ttl)
}

func (g *HTTPSubstanceGetter) OpenAppendLeaseFor(
	owner *MatterLoop,
	ctxDir, matterID, ext string,
	expectedRev, baseBytes, baseLines int64,
	framing, srcIntentionID string,
	stagedMatter []byte,
	ttl time.Duration,
	expectedSHA256 ...string,
) (SubstanceHTTPHandle, error) {
	if matterID == "" || baseBytes < 0 || baseLines < 0 {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenAppendLease: invalid binding")
	}
	if ttl <= 0 {
		ttl = g.defaultTTL
	}
	if g.BaseURL() == "" {
		return SubstanceHTTPHandle{}, fmt.Errorf("substance http not running")
	}
	rid, err := randTok(18)
	if err != nil {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenAppendLease: create resource id: %w", err)
	}
	tok, err := randTok(24)
	if err != nil {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenAppendLease: create bearer token: %w", err)
	}
	if !validSubstanceFormat(ext) {
		return SubstanceHTTPHandle{}, fmt.Errorf("lease: invalid substance format %q", ext)
	}
	matterRoot := filepath.Join(ctxDir, matterDirName)
	finalSub := filepath.Join(matterRoot, matterID+"."+ext)
	tmpSub := finalSub + "." + rid + ".append" + tmpSuffix
	tmpMatter := filepath.Join(matterRoot, matterID+matterDescriptorSuffix+"."+rid+".append"+tmpSuffix)
	if len(stagedMatter) == 0 {
		return SubstanceHTTPHandle{}, fmt.Errorf("OpenAppendLease: empty staged matter descriptor")
	}
	expires, maxExpires := g.leaseTimes(ttl)
	lz := &lease{
		owner: owner, rid: rid, tok: tok, mode: leaseAppend, matter: matterID, rev: expectedRev,
		srcIntentionID: srcIntentionID, expires: expires, maxExpires: maxExpires, ctxDir: ctxDir,
		matterRoot: matterRoot, substancePath: finalSub, tmpSubstancePath: tmpSub,
		tmpMatterPath: tmpMatter, stagedMatter: append([]byte(nil), stagedMatter...),
		baseBytes: baseBytes, baseLines: baseLines, framing: framing,
		expectedSHA256: firstString(expectedSHA256),
	}
	g.mu.Lock()
	g.leases[rid] = lz
	g.mu.Unlock()
	g.traceLease(circulation.ValueTraceLeaseOpen, srcIntentionID, lz, map[string]any{
		"mode": "append", "expires_at": lz.expires.UnixNano(), "expectedRev": expectedRev,
		"expected_byte_size": baseBytes, "matter_id": matterID,
	})
	return SubstanceHTTPHandle{
		Kind: circulation.ValueDataKindHTTP, BaseURL: g.BaseURL(), Path: substancePathPrefix + rid,
		RID: rid, Tok: tok, ExpiresAt: lz.expires.UnixNano(), Rev: expectedRev, Method: http.MethodPut,
	}, nil
}

func firstString(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func optionalExpectedSHA256(params map[string]any) (string, error) {
	raw, exists := params[circulation.KeyExpectedSHA256]
	if !exists {
		return "", nil
	}
	value, ok := raw.(string)
	value = strings.ToLower(strings.TrimSpace(value))
	if !ok || len(value) != sha256.Size*2 {
		return "", errors.New("expected_sha256 must be a 64-character hexadecimal SHA-256 digest")
	}
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != sha256.Size {
		return "", errors.New("expected_sha256 must be a 64-character hexadecimal SHA-256 digest")
	}
	return value, nil
}

// closeLease
//
// Functional role (Brique DSL):
// - remove one lease from registry, emit closure or expiry trace, and complete the lease once.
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
//   - trace fields may be emitted indirectly by `traceLease`.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - kind, ts, and trace when forwarding lease-close or lease-expired traces.
// - On error:
//   - none.
//
// State/Storage Effects:
// - removes one lease from the in-memory registry.
// - removes lease-owned temporary files, except recovery evidence retained after a partial commit.
//
// Inputs:
//
// - rid string, why string.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Empty `rid` is ignored; unknown leases produce no effect.
//

func (g *HTTPSubstanceGetter) closeLease(rid string, why string) {
	if rid == "" {
		return
	}
	g.mu.Lock()
	lz := g.leases[rid]
	delete(g.leases, rid)
	g.mu.Unlock()
	if lz != nil {
		if lz.mode == leaseWrite || lz.mode == leaseAppend {
			if why != "fail:recovery_pending" {
				_ = os.Remove(lz.tmpSubstancePath)
			}
			if why != "fail:recovery_pending" {
				_ = os.Remove(lz.tmpMatterPath)
			}
		}
		if why == "expired" {
			g.traceLease(circulation.ValueTraceLeaseExpired, lz.srcIntentionID, lz, map[string]any{
				"why":       why,
				"matter_id": lz.matter,
				"rev":       lz.rev,
			})
		} else {
			g.traceLease(circulation.ValueTraceLeaseClose, lz.srcIntentionID, lz, map[string]any{
				"why":       why,
				"matter_id": lz.matter,
				"rev":       lz.rev,
			})
		}
	}
}

// sweeperLoop
//
// Functional role (Brique DSL):
// - periodically scan lease registry and close expired leases until getter shutdown.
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
//   - trace fields may be emitted indirectly by `closeLease`.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - kind, ts, and trace may be emitted for expired leases.
// - On error:
//   - none.
//
// State/Storage Effects:
// - periodically scans the in-memory lease registry and closes expired leases.
//
// Inputs:
//
// - none.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Sweep period falls back to 1 second when unset or non-positive.
//

func (g *HTTPSubstanceGetter) sweeperLoop() {
	tick := g.sweep
	if tick <= 0 {
		tick = 1 * time.Second
	}
	t := time.NewTicker(tick)
	defer t.Stop()

	for {
		select {
		case <-g.done:
			return
		case now := <-t.C:
			expired := make([]string, 0, 8)
			bodies := make([]io.Closer, 0, 2)

			g.mu.Lock()
			for rid, lz := range g.leases {
				if lz == nil {
					continue
				}
				if lz.uploading && !lz.uploadDeadline.IsZero() && now.After(lz.uploadDeadline) {
					if lz.uploadBody != nil {
						bodies = append(bodies, lz.uploadBody)
					}
					lz.uploadBody = nil
					lz.uploadDeadline = time.Time{}
					lz.uploading = false
					expired = append(expired, rid)
				} else if !lz.uploading && lz.expired(now) {
					expired = append(expired, rid)
				}
			}
			g.mu.Unlock()
			for _, body := range bodies {
				_ = body.Close()
			}

			if len(expired) == 0 {
				continue
			}
			for _, rid := range expired {
				g.closeLease(rid, "expired")
			}
		}
	}
}
