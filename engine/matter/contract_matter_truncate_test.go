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

// Contract tests of matter.truncate (engine/matter/capacity/matter.truncate.json).

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

func (c *matterContract) writeDescriptor(id string, doc map[string]any) {
	c.t.Helper()
	raw, err := json.Marshal(doc)
	if err == nil {
		err = os.WriteFile(filepath.Join(c.root, matterDirName, id+matterDescriptorSuffix), raw, 0o644)
	}
	if err != nil {
		c.t.Fatal(err)
	}
}

func truncateParams(id string, revision, bytes int64, unit string, size int64) map[string]any {
	return map[string]any{circulation.KeyMatterID: id, circulation.KeyExpectedRevision: revision, circulation.KeyExpectedByteSize: bytes,
		circulation.KeyTruncateTo: map[string]any{circulation.KeyUnit: unit, circulation.KeySize: size}}
}

//brique:covers matter.truncate | Revision and committed dimensions advance atomically.
//brique:covers matter.truncate | The operation uses replacement rather than in-place truncation
func TestMatterTruncateContractCommitsDimensionsAndStalesOlderLeases(t *testing.T) {
	c := newMatterContract(t)
	revision := c.createFramed("log", "txt", circulation.ValueFramingLines, "one\ntwo\nthree\n")
	c.loop.inlineMaxBytes = 1
	data, _ := c.ok(c.call("matter.read", map[string]any{circulation.KeyMatterID: "log", circulation.KeyReadMode: "data"}))[circulation.KeyData].(map[string]any)
	lease, ok := data["http"].(SubstanceHTTPHandle)
	if !ok {
		t.Fatalf("no read lease: %#v", data)
	}
	out := c.ok(c.call("matter.truncate", truncateParams("log", revision, 14, circulation.ValueFramingLines, 1)))
	next, _ := out[circulation.KeyRevision].(int64)
	if next <= revision || out[circulation.KeyTotalBytes] != int64(4) || out["previous_total_bytes"] != int64(14) {
		t.Fatalf("truncate: %v", out)
	}
	brique, _ := c.descriptor("log")[circulation.KeyBrique].(map[string]any)
	if c.substance("log", "txt") != "one\n" || shared.AnyToInt64(brique[circulation.KeySubstanceSizeBytes]) != 4 ||
		shared.AnyToInt64(brique[circulation.KeySubstanceLineCount]) != 1 || shared.AnyToInt64(brique[circulation.KeyRevision]) != next {
		t.Fatalf("descriptor %v, substance %q", brique, c.substance("log", "txt"))
	}
	if entry, _ := c.loop.catalogGetMatter("log"); entry.Brique[circulation.KeyRevision] != next {
		t.Fatalf("catalog revision %v, want %d", entry.Brique[circulation.KeyRevision], next)
	}
	recorder := httptest.NewRecorder()
	c.loop.subHTTP.handleSubstance(recorder, httptest.NewRequest(http.MethodGet, lease.Path+"?tok="+lease.Tok, nil))
	if recorder.Code == http.StatusOK {
		t.Fatalf("a lease opened before the truncate still serves %q", recorder.Body.String())
	}
}

//brique:covers matter.truncate | Both guards are mandatory.
//brique:covers matter.truncate | A line-framed byte target must be an LF boundary.
//brique:covers matter.truncate | code invalid, reason "matter id is missing"
//brique:covers matter.truncate | code invalid, reason "request invalid"
func TestMatterTruncateContractRejectsMalformedTargets(t *testing.T) {
	c := newMatterContract(t)
	revision := c.createFramed("log", "txt", circulation.ValueFramingLines, "one\ntwo\n")
	binRevision := c.createFramed("bin", "data", circulation.ValueFramingBytes, "abc")
	before := c.snapshot()
	c.fails(c.call("matter.truncate", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterID)
	noRevision := truncateParams("log", revision, 8, circulation.ValueFramingBytes, 4)
	delete(noRevision, circulation.KeyExpectedRevision)
	c.fails(c.call("matter.truncate", noRevision), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	noBytes := truncateParams("log", revision, 8, circulation.ValueFramingBytes, 4)
	delete(noBytes, circulation.KeyExpectedByteSize)
	c.fails(c.call("matter.truncate", noBytes), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	notObject := truncateParams("log", revision, 8, circulation.ValueFramingBytes, 4)
	notObject[circulation.KeyTruncateTo] = 4
	c.fails(c.call("matter.truncate", notObject), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.truncate", truncateParams("log", revision, 8, circulation.ValueFramingBytes, -1)), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.truncate", truncateParams("log", revision, 8, circulation.ValueFramingBytes, 9)), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.truncate", truncateParams("log", revision, 8, circulation.ValueFramingLines, 3)), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.truncate", truncateParams("bin", binRevision, 3, circulation.ValueFramingLines, 1)), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.truncate", truncateParams("log", revision, 8, circulation.ValueFramingBytes, 2)), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidPayload)
	c.unchanged(before, "a malformed truncate")
	// A byte target on an LF boundary is accepted.
	c.ok(c.call("matter.truncate", truncateParams("log", revision, 8, circulation.ValueFramingBytes, 4)))
}

//brique:covers matter.truncate | code refused, reason "matter mode incompatible with write"
//brique:covers matter.truncate | code refused, reason "matter id is unknown"
//brique:covers matter.truncate | code refused, reason revision_mismatch
//brique:covers matter.truncate | code refused, reason byte_size_mismatch
func TestMatterTruncateContractRefusalsChangeNothing(t *testing.T) {
	c := newMatterContract(t)
	revision := c.create("notes", "txt", "abcdef")
	wrapped := c.create("wrapped", "txt", "x")
	descriptor := c.descriptor("wrapped")
	descriptor[circulation.KeyBrique].(map[string]any)[circulation.KeySubstanceMode] = circulation.ValueModeWrapper
	c.writeDescriptor("wrapped", descriptor)
	before := c.snapshot()
	c.fails(c.call("matter.truncate", truncateParams("ghost", revision, 6, circulation.ValueFramingBytes, 1)), circulation.ValueCodeRefused, circulation.ValueReasonUnknownMatter)
	c.fails(c.call("matter.truncate", truncateParams("notes", revision+1, 6, circulation.ValueFramingBytes, 1)), circulation.ValueCodeRefused, circulation.ValueReasonRevisionMismatch)
	c.fails(c.call("matter.truncate", truncateParams("notes", revision, 7, circulation.ValueFramingBytes, 1)), circulation.ValueCodeRefused, "byte_size_mismatch")
	c.fails(c.call("matter.truncate", truncateParams("wrapped", wrapped, 1, circulation.ValueFramingBytes, 0)), circulation.ValueCodeRefused, circulation.ValueReasonDataNotWritableInMode)
	c.unchanged(before, "a refused truncate")
}

//brique:covers matter.truncate | The Matter write guards of engine/README.md
func TestMatterTruncateContractHonoursTheWriteGuards(t *testing.T) {
	c := newMatterContract(t)
	revision := c.create("notes", "txt", "abcdef")
	pendingRevision := c.create("pending", "txt", "abcdef")
	if err := writeMatterTransactionRecord(filepath.Join(c.root, matterDirName), matterTransaction{Version: 1, MatterID: "pending", Op: "write"}); err != nil {
		t.Fatal(err)
	}
	c.loop.quarantined = map[string]string{"held": "unrecoverable journal"}
	before := c.snapshot()
	c.fails(c.call("matter.truncate", truncateParams("held", revision, 6, circulation.ValueFramingBytes, 1)), circulation.ValueCodeUnavailable, circulation.ValueReasonMatterQuarantined)
	c.fails(c.call("matter.truncate", truncateParams("pending", pendingRevision, 6, circulation.ValueFramingBytes, 1)), circulation.ValueCodeInternal, circulation.ValueReasonRecoveryPending)
	withFreeDisk(t, 1<<20, nil)
	c.loop.minFreeDiskBytes = 64 << 20
	c.fails(c.call("matter.truncate", truncateParams("notes", revision, 6, circulation.ValueFramingBytes, 1)), circulation.ValueCodeRefused, circulation.ValueReasonDiskSpaceLow)
	c.unchanged(before, "a guarded truncate")

	// An external caller is metered like for every other heavy mutation.
	w := newSubscriptionWorld(t)
	w.loop.minFreeDiskBytes = 0
	w.loop.subHTTP.heavyBudget = newOwnerByteBudget(1, 0)
	_ = w.call(leaseTestID1, truncateParams("absent", 1, 1, circulation.ValueFramingBytes, 0), w.loop.capMatterTruncate)
	got := w.call(leaseTestID1, truncateParams("absent", 1, 1, circulation.ValueFramingBytes, 0), w.loop.capMatterTruncate)
	if got.Error == nil || got.Error.Code != circulation.ValueCodeRefused || got.Error.Details[circulation.KeyReason] != circulation.ValueReasonRateLimited {
		t.Fatalf("the second truncate inside an exhausted budget: %+v", got)
	}
}
