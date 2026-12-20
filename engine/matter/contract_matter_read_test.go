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

// Contract tests of matter.read (engine/matter/capacity/matter.read.json).

import (
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
)

//brique:covers matter.read | matter.read never mutates the addressed matter.
//brique:covers matter.read | When read_mode is omitted, the runtime defaults to exposing all readable sections.
//brique:covers matter.read | A successful response always includes matter_id and every requested readable section
//brique:covers matter.read | When data is requested in brique mode, the payload exposes either inline bytes metadata or an HTTP lease handle
func TestMatterReadContractExposesEverySectionWithoutChange(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "hello")
	before := c.snapshot()
	out := c.ok(c.call("matter.read", map[string]any{circulation.KeyMatterID: "notes"}))
	for _, key := range []string{circulation.KeyMatterID, circulation.KeyMeaning, circulation.KeyFunctional, circulation.KeyBrique, circulation.KeyData} {
		if _, ok := out[key]; !ok {
			t.Fatalf("default read lacks %s: %v", key, out)
		}
	}
	if data, _ := out[circulation.KeyData].(map[string]any); data[circulation.KeyBytes] != "hello" {
		t.Fatalf("inline data: %v", out[circulation.KeyData])
	}
	c.unchanged(before, "a read")
	// Above the inline limit the same read hands out a download lease instead of the bytes.
	c.loop.inlineMaxBytes = 2
	data := c.ok(c.call("matter.read", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyReadMode: "data"}))[circulation.KeyData]
	leased, _ := data.(map[string]any)
	if handle, ok := leased["http"].(SubstanceHTTPHandle); !ok || leased[circulation.KeyKind] != "http" || handle.Method != "GET" || handle.Tok == "" {
		t.Fatalf("large data: %#v", data)
	}
	c.unchanged(before, "a leased read")
}

//brique:covers matter.read | code invalid, reason "matter id is missing"
//brique:covers matter.read | code refused, reason "matter id is not in the catalogue"
//brique:covers matter.read | code invalid, reason "payload is invalid" or "request invalid"
//brique:covers matter.read | code refused, reason "payload is missing"
func TestMatterReadContractRefusals(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "hello")
	c.fails(c.call("matter.read", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterID)
	c.fails(c.call("matter.read", map[string]any{circulation.KeyMatterID: "absent"}),
		circulation.ValueCodeRefused, circulation.ValueReasonMatterNotInCatalog)
	resp := c.call("matter.read", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyReadMode: "data",
		circulation.KeyDataRange: map[string]any{circulation.KeyUnit: "pages", circulation.KeyOffset: int64(0)}})
	if resp.Status != circulation.ValueStatusError || resp.Error.Code != circulation.ValueCodeInvalid {
		t.Fatalf("malformed data_range: %+v", resp)
	}
	if reason := resp.Error.Details[circulation.KeyReason]; reason != circulation.ValueReasonInvalidPayload && reason != circulation.ValueReasonInvalidRequest {
		t.Fatalf("malformed data_range reason %v", reason)
	}
	if err := os.Remove(filepath.Join(c.root, matterDirName, "notes.txt")); err != nil {
		t.Fatal(err)
	}
	c.fails(c.call("matter.read", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyReadMode: "data"}),
		circulation.ValueCodeRefused, circulation.ValueReasonMissingPayload)
}

//brique:covers matter.read | code unavailable, reason lease_unbound, outcome not_run
func TestMatterReadContractAnUnboundLeaseDoesNothing(t *testing.T) {
	w, comm := newUnboundLeaseWorld(t, "secret-bytes")
	w.loop.inlineMaxBytes = 2
	got := w.callAsClosedBrowser(comm, "matter.read", map[string]any{circulation.KeyMatterID: "upload", circulation.KeyReadMode: "data"})
	assertLeaseUnbound(t, w, got)
}

//brique:covers matter.read | code refused, reason quota_reached
//brique:covers MG-3
func TestMatterReadContractRefusesALeaseBeyondTheQuota(t *testing.T) {
	w, comm := newUnboundLeaseWorld(t, "secret-bytes")
	w.loop.inlineMaxBytes = 2
	const channel = "live-channel"
	if !w.registry.ActivateUIChannel("local_ui", channel) {
		t.Fatal("could not activate the browser channel")
	}
	ids := []string{leaseTestID1, leaseTestID2, "123e4567-e89b-42d3-a456-426614174003",
		"123e4567-e89b-42d3-a456-426614174004", "123e4567-e89b-42d3-a456-426614174005"}
	params := map[string]any{circulation.KeyMatterID: "upload", circulation.KeyReadMode: "data"}
	for i := 0; i < maxExternalLeasesPerOwner; i++ {
		if got := w.callAsBrowser(comm, channel, ids[i], "matter.read", params); got.Status != circulation.ValueStatusOK {
			t.Fatalf("lease %d: %+v", i+1, got.Error)
		}
	}
	got := w.callAsBrowser(comm, channel, ids[maxExternalLeasesPerOwner], "matter.read", params)
	if got.Error == nil || got.Error.Code != circulation.ValueCodeRefused || got.Error.Details[circulation.KeyReason] != circulation.ValueReasonQuotaReached {
		t.Fatalf("lease beyond the quota: %+v", got)
	}
}

//brique:covers matter.read | code internal, reason algorithm_robustness_failed or "failure during IO operation"
func TestMatterReadContractAnUnreadableDescriptorIsInternal(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "hello")
	if err := os.WriteFile(filepath.Join(c.root, matterDirName, "notes"+matterDescriptorSuffix), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	resp := c.call("matter.read", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyReadMode: "meaning"})
	c.fails(resp, circulation.ValueCodeInternal, circulation.ValueReasonAlgoFailure)
}
