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

// Harness of the Matter contract tests (contract_<capacity>_test.go): every call
// goes through the family's own dispatch (handleInboxMessage, runJob), as an
// admitted Intention does, so the common guarantees of engine/README.md apply.
// engine/capacity_coverage_test.go checks which contract clauses they prove.

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

type matterContract struct {
	t    *testing.T
	loop *MatterLoop
	comm chan circulation.Message
	root string
	// seen keeps the Intentions the loop emitted while a call was awaited (events, delegations).
	seen []circulation.Intention
}

var matterContractSeq atomic.Int64

func newMatterContract(t *testing.T) *matterContract {
	t.Helper()
	l, comm, root := newMatterLoopHarness(t)
	t.Cleanup(l.Stop)
	// Leases are opened without serving them: a base URL is enough to hand out a handle.
	l.subHTTP.srvMu.Lock()
	l.subHTTP.baseURL = "http://127.0.0.1:1"
	l.subHTTP.srvMu.Unlock()
	return &matterContract{t: t, loop: l, comm: comm, root: root}
}

// call sends one Intention through the family dispatch and returns its final
// response (a running response is skipped).
func (c *matterContract) call(capacity string, params map[string]any) circulation.Response {
	c.t.Helper()
	return c.send(circulation.Intention{
		IntentionID: "contract-" + strings.ReplaceAll(capacity, ".", "-") + "-" + itoa(matterContractSeq.Add(1)),
		To:          circulation.Address{Context: "/ctx/matter-a", Cap: capacity, Type: circulation.ValueTypeMatter},
		From:        circulation.Address{Context: "/ctx/caller", Type: circulation.ValueTypeUser},
		Params:      params, AwaitResponse: true,
	})
}

func (c *matterContract) send(in circulation.Intention) circulation.Response {
	c.t.Helper()
	c.loop.handleInboxMessage(circulation.Message{Kind: circulation.ValueKindIntention, Intention: in})
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-c.comm:
			if m.Kind == circulation.ValueKindIntention {
				c.seen = append(c.seen, m.Intention)
				continue
			}
			if m.Kind != circulation.ValueKindResponse || m.Response.IntentionID != in.IntentionID ||
				m.Response.Status == circulation.ValueStatusRunning {
				continue
			}
			return m.Response
		case <-deadline:
			c.t.Fatalf("%s: no final response", in.To.Cap)
			return circulation.Response{}
		}
	}
}

// emitted returns, and forgets, the Intentions emitted so far, including those
// still queued.
func (c *matterContract) emitted() []circulation.Intention {
	for {
		select {
		case m := <-c.comm:
			if m.Kind == circulation.ValueKindIntention {
				c.seen = append(c.seen, m.Intention)
			}
			continue
		case <-time.After(50 * time.Millisecond):
		}
		break
	}
	out := c.seen
	c.seen = nil
	return out
}

func itoa(n int64) string {
	const digits = "0123456789"
	if n == 0 {
		return "0"
	}
	var out []byte
	for n > 0 {
		out = append([]byte{digits[n%10]}, out...)
		n /= 10
	}
	return string(out)
}

// ok asserts a successful response and returns its payload.
func (c *matterContract) ok(resp circulation.Response) map[string]any {
	c.t.Helper()
	if resp.Status != circulation.ValueStatusOK {
		c.t.Fatalf("expected ok, got %s %+v", resp.Status, resp.Error)
	}
	return resp.Payload
}

// fails asserts an error response with this code and reason.
func (c *matterContract) fails(resp circulation.Response, code, reason string) {
	c.t.Helper()
	if resp.Status != circulation.ValueStatusError || resp.Error == nil {
		c.t.Fatalf("expected %s/%s, got %s %+v", code, reason, resp.Status, resp.Payload)
	}
	got, _ := resp.Error.Details[circulation.KeyReason].(string)
	if resp.Error.Code != code || got != reason {
		c.t.Fatalf("expected %s/%q, got %s/%q (%s)", code, reason, resp.Error.Code, got, resp.Error.Message)
	}
	if resp.Error.Origin != circulation.ValueOriginMatter {
		c.t.Fatalf("origin %q, want matter", resp.Error.Origin)
	}
}

// snapshot is a digest of every file of the Context's Matter and structure
// directories: equal snapshots mean nothing was changed.
func (c *matterContract) snapshot() string {
	c.t.Helper()
	var lines []string
	for _, dir := range []string{matterDirName, structureDirName} {
		base := filepath.Join(c.root, dir)
		_ = filepath.WalkDir(base, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || entry.IsDir() {
				return nil
			}
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil
			}
			sum := sha256.Sum256(raw)
			rel, _ := filepath.Rel(c.root, path)
			lines = append(lines, rel+" "+hex.EncodeToString(sum[:]))
			return nil
		})
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func (c *matterContract) unchanged(before string, what string) {
	c.t.Helper()
	if after := c.snapshot(); after != before {
		c.t.Fatalf("%s changed the Matter directory:\nbefore:\n%s\nafter:\n%s", what, before, after)
	}
}

// create makes a brique-mode Matter with an inline payload and returns its revision.
func (c *matterContract) create(id, format, payload string) int64 {
	c.t.Helper()
	return c.createFramed(id, format, "", payload)
}

func (c *matterContract) createFramed(id, format, framing, payload string) int64 {
	c.t.Helper()
	brique := map[string]any{circulation.KeySubstanceMode: circulation.ValueModeBrique}
	if framing != "" {
		brique[circulation.KeySubstanceFraming] = framing
	}
	params := map[string]any{
		circulation.KeyMatterID: id,
		circulation.KeyMatter: map[string]any{
			circulation.KeyBrique:     brique,
			circulation.KeyFunctional: map[string]any{circulation.KeyFormat: format},
			circulation.KeyObjective:  map[string]any{"name": id},
		},
	}
	if payload != "" {
		params[circulation.KeyPayload] = payload
	}
	out := c.ok(c.call("matter.create", params))
	revision, _ := out[circulation.KeyRevision].(int64)
	if revision <= 0 {
		c.t.Fatalf("create %s: revision %v", id, out[circulation.KeyRevision])
	}
	return revision
}

func (c *matterContract) substance(id, format string) string {
	c.t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.root, matterDirName, id+"."+format))
	if err != nil {
		c.t.Fatalf("substance %s: %v", id, err)
	}
	return string(raw)
}

// newUnboundLeaseWorld is a Matter loop with one brique Matter "upload" whose
// leases are handed to a browser channel that is already closed: no lease can
// be bound to that caller.
func newUnboundLeaseWorld(t *testing.T, payload string) (*leaseWorld, chan circulation.Message) {
	t.Helper()
	w := newLeaseWorld(t)
	comm := make(chan circulation.Message, 16)
	w.loop.frame.FamIn[shared.FamilyComm] = matterDeliveryBridge(comm, 16)
	w.getter.srvMu.Lock()
	w.getter.baseURL = "http://127.0.0.1:1"
	w.getter.srvMu.Unlock()
	w.loop.capMatterCreate(circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: "create-upload", Params: map[string]any{circulation.KeyMatterID: "upload", circulation.KeyPayload: payload},
	}})
	if created := recvMatterLoopMsg(t, comm, "create"); created.Response.Status != circulation.ValueStatusOK {
		t.Fatalf("create: %+v", created.Response.Error)
	}
	return w, comm
}

func (w *leaseWorld) callAsClosedBrowser(comm chan circulation.Message, capacity string, params map[string]any) circulation.Response {
	return w.callAsBrowser(comm, "closed-channel", leaseTestID1, capacity, params)
}

// callAsBrowser calls a Matter capacity as a local UI on channel (active only if
// the test activated it).
func (w *leaseWorld) callAsBrowser(comm chan circulation.Message, channel, id, capacity string, params map[string]any) circulation.Response {
	t := w.t
	t.Helper()
	admitted, err := w.runtime.AdmitLocalUI()
	if err != nil {
		t.Fatal(err)
	}
	delivery, err := junction.AdmitLocalUI(admitted, channel, "root", circulation.Message{
		Kind: circulation.ValueKindIntention,
		Intention: circulation.Intention{
			IntentionID: id, AwaitResponse: true,
			To:     circulation.Address{Context: circulation.ContextID(w.loop.frame.CtxId), Type: "matter", Cap: capacity},
			Params: params,
		},
	}, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	message, _ := delivery.Message()
	cleanup, err := w.loop.bindExternalRequest(delivery)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	w.loop.caps[capacity](w.loop, message)
	return recvMatterLoopMsg(t, comm, capacity).Response
}

func assertLeaseUnbound(t *testing.T, w *leaseWorld, got circulation.Response) {
	t.Helper()
	problem := got.Error
	if problem == nil || problem.Code != circulation.ValueCodeUnavailable ||
		problem.Details[circulation.KeyReason] != circulation.ValueReasonLeaseUnbound || problem.Details[circulation.KeyOutcome] != circulation.ValueOutcomeNotRun {
		t.Fatalf("unbound lease answer: %+v", got)
	}
	w.getter.mu.Lock()
	open := len(w.getter.leases)
	w.getter.mu.Unlock()
	if open != 0 {
		t.Fatalf("%d lease(s) left open", open)
	}
}
