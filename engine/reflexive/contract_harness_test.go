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

// Harness of the Reflexive contract tests (contract_*_test.go): every call goes
// through the family dispatch (handleInboxMessage), so the common guarantees of
// engine/README.md (Engine capacity contract) apply as in production.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

type reflexiveContract struct {
	t    *testing.T
	loop *ReflexiveLoop
	comm chan circulation.Message
	root string
	from circulation.Address

	waitMu  sync.Mutex
	waiters map[string]chan circulation.Response
}

var reflexiveContractSeq atomic.Int64

// newReflexiveContract is a Reflexive loop on an empty Context /root.
func newReflexiveContract(t *testing.T) *reflexiveContract {
	t.Helper()
	return newReflexiveContractAt(t, shared.RootContextID)
}

// newReflexiveContractAt is the Reflexive loop of the Context ctxID (its directory
// is a fresh temporary directory).
func newReflexiveContractAt(t *testing.T, ctxID string) *reflexiveContract {
	t.Helper()
	root := t.TempDir()
	comm := make(chan circulation.Message, 256)
	frame := &junction.ContextRegistry{
		CtxId: ctxID, ContextDir: root,
		FamIn: junction.FamiliesInChanRegistry{shared.FamilyComm: reflexiveDeliveryBridge(comm, 256)},
	}
	frame.SetLocalAuthority(junction.MustLocalAuthority("context:" + ctxID))
	c := &reflexiveContract{t: t, loop: NewReflexiveLoop(frame, nil), comm: comm, root: root,
		from: circulation.Address{Context: "/root/caller", Type: circulation.ValueTypeUser}}
	t.Cleanup(c.loop.Stop)
	c.waiters = map[string]chan circulation.Response{}
	go c.route()
	c.put("context.json", `{"brique":{"ctx_name":"root","children_list":[]}}`)
	return c
}

// put writes a file of the Context (relative slash path).
func (c *reflexiveContract) put(rel, content string) {
	c.t.Helper()
	p := filepath.Join(c.root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		c.t.Fatal(err)
	}
}

func (c *reflexiveContract) read(rel string) string {
	c.t.Helper()
	raw, err := os.ReadFile(filepath.Join(c.root, filepath.FromSlash(rel)))
	if err != nil {
		c.t.Fatalf("read %s: %v", rel, err)
	}
	return string(raw)
}

func (c *reflexiveContract) call(capacity string, params map[string]any) circulation.Response {
	c.t.Helper()
	return c.callFrom(c.from, capacity, params)
}

func (c *reflexiveContract) callFrom(from circulation.Address, capacity string, params map[string]any) circulation.Response {
	c.t.Helper()
	id := "contract-" + strings.ReplaceAll(capacity, ".", "-") + "-" + strconv.FormatInt(reflexiveContractSeq.Add(1), 10)
	answer := make(chan circulation.Response, 1)
	c.waitMu.Lock()
	c.waiters[id] = answer
	c.waitMu.Unlock()
	c.loop.handleInboxMessage(circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: id, AwaitResponse: true, From: from, Params: params,
		To: circulation.Address{Context: circulation.ContextID(c.loop.frame.CtxId), Cap: capacity, Type: circulation.ValueTypeReflexive},
	}})
	select {
	case resp := <-answer:
		return resp
	case <-time.After(10 * time.Second):
		c.t.Fatalf("%s: no final response", capacity)
		return circulation.Response{}
	}
}

// route hands each final response to the call waiting for it, so that calls may
// run concurrently.
func (c *reflexiveContract) route() {
	for m := range c.comm {
		if m.Kind != circulation.ValueKindResponse || m.Response.Status == circulation.ValueStatusRunning {
			continue
		}
		c.waitMu.Lock()
		answer := c.waiters[m.Response.IntentionID]
		delete(c.waiters, m.Response.IntentionID)
		c.waitMu.Unlock()
		if answer != nil {
			answer <- m.Response
		}
	}
}

// ok asserts a successful response and returns its payload as plain JSON values.
func (c *reflexiveContract) ok(resp circulation.Response) map[string]any {
	c.t.Helper()
	if resp.Status != circulation.ValueStatusOK {
		c.t.Fatalf("expected ok, got %s %+v", resp.Status, resp.Error)
	}
	return plainJSON(c.t, resp.Payload)
}

func (c *reflexiveContract) fails(resp circulation.Response, code, reason string) {
	c.t.Helper()
	if resp.Status != circulation.ValueStatusError || resp.Error == nil {
		c.t.Fatalf("expected %s/%s, got %s %+v", code, reason, resp.Status, resp.Payload)
	}
	got, _ := resp.Error.Details[circulation.KeyReason].(string)
	if resp.Error.Code != code || got != reason {
		c.t.Fatalf("expected %s/%q, got %s/%q (%s)", code, reason, resp.Error.Code, got, resp.Error.Message)
	}
}

// items returns the result list of a multi-element answer.
func (c *reflexiveContract) items(payload map[string]any) []map[string]any {
	c.t.Helper()
	raw, _ := payload[circulation.KeyResult].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, item := range raw {
		m, _ := item.(map[string]any)
		out = append(out, m)
	}
	return out
}

// itemError returns the code and details.reason of a failed item.
func itemError(item map[string]any) (string, string) {
	problem, _ := item[circulation.KeyError].(map[string]any)
	code, _ := problem[circulation.KeyCode].(string)
	details, _ := problem[circulation.KeyDetails].(map[string]any)
	reason, _ := details[circulation.KeyReason].(string)
	return code, reason
}

func plainJSON(t *testing.T, v any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// snapshot is a digest of every file under the Context: equal snapshots mean
// nothing was changed on disk.
func (c *reflexiveContract) snapshot() string {
	c.t.Helper()
	var lines []string
	_ = filepath.WalkDir(c.root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		info, _ := d.Info()
		raw, _ := os.ReadFile(p)
		rel, _ := filepath.Rel(c.root, p)
		lines = append(lines, rel+" "+strconv.Itoa(len(raw))+" "+info.ModTime().String())
		return nil
	})
	return strings.Join(lines, "\n")
}

func (c *reflexiveContract) unchanged(before, what string) {
	c.t.Helper()
	if after := c.snapshot(); after != before {
		c.t.Fatalf("%s changed the Context:\nbefore:\n%s\nafter:\n%s", what, before, after)
	}
}
