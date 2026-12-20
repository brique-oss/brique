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

package context

// Contract tests of context.start, context.stop and context.restart
// (engine/reflexive/capacity/context.*.json), served by the control loop.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

type controlContract struct {
	t      *testing.T
	parent *ContextLoop
	out    chan circulation.Message
	seq    int
}

// newControlContract runs the control loop of a running /parent Context whose
// directory holds the given children (each with its context.json).
func newControlContract(t *testing.T, children ...string) *controlContract {
	t.Helper()
	dir := t.TempDir()
	for _, name := range children {
		writeChildContextFixture(t, dir, name)
	}
	parent := newContextLoopHarness(shared.ContextRunning)
	parent.dir = dir
	parent.frame.CtxId = "/parent"
	parent.frame.CtxCommReg = junction.NewContextCommRegistry()
	out := make(chan circulation.Message, 16)
	parent.frame.FamIn = junction.FamiliesInChanRegistry{shared.FamilyComm: contextDeliveryBridge(out, 16)}
	parent.frame.SetLocalAuthority(contextTestAuthority)
	parent.wg.Add(1)
	go func() { defer parent.wg.Done(); parent.run() }()
	t.Cleanup(parent.Stop)
	return &controlContract{t: t, parent: parent, out: out}
}

func (c *controlContract) call(capacity string, params map[string]any) circulation.Response {
	c.t.Helper()
	c.seq++
	id := "control-" + capacity + "-" + string(rune('a'+c.seq%26))
	c.parent.ctrl <- contextTestDelivery(circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: id, Params: params,
		To:   circulation.Address{Context: "/parent", Cap: capacity, Type: circulation.ValueTypeControl},
		From: circulation.Address{Context: "/caller", Type: circulation.ValueTypeUser},
	}})
	select {
	case msg := <-c.out:
		if msg.Response.IntentionID != id {
			c.t.Fatalf("answer to another call: %#v", msg.Response)
		}
		return msg.Response
	case <-time.After(10 * time.Second):
		c.t.Fatalf("%s: no answer", capacity)
		return circulation.Response{}
	}
}

// results checks the shape of an answer and returns its per-child entries.
func (c *controlContract) results(resp circulation.Response, wantOK bool) []map[string]any {
	c.t.Helper()
	var raw any
	if wantOK {
		if resp.Status != circulation.ValueStatusOK || resp.Error != nil {
			c.t.Fatalf("expected ok: %#v", resp)
		}
		raw = resp.Payload[circulation.KeyResult]
	} else {
		if resp.Status != circulation.ValueStatusError || resp.Error == nil || resp.Error.Code != circulation.ValueCodeRefused ||
			resp.Error.Origin != circulation.ValueOriginControl || resp.Error.Details[circulation.KeyReason] != reasonChildOperationFailed {
			c.t.Fatalf("expected refused/child_operation_failed from control: %#v", resp)
		}
		raw = resp.Error.Details[circulation.KeyResult]
	}
	entries, ok := raw.([]map[string]any)
	if !ok {
		c.t.Fatalf("result is not a per-child list: %#v", raw)
	}
	for _, entry := range entries {
		reason, hasReason := entry[circulation.KeyReason].(string)
		if entry[circulation.KeyOK] == true && hasReason || entry[circulation.KeyOK] == false && reason == "" {
			c.t.Fatalf("a reason goes with ok=false and only then: %v", entry)
		}
	}
	return entries
}

func outcome(entries []map[string]any) map[string]bool {
	out := map[string]bool{}
	for _, entry := range entries {
		out[entry[circulation.KeyChild].(string)] = entry[circulation.KeyOK].(bool)
	}
	return out
}

func order(entries []map[string]any) []string {
	out := []string{}
	for _, entry := range entries {
		out = append(out, entry[circulation.KeyChild].(string))
	}
	return out
}

func (c *controlContract) child(name string) *ContextLoop {
	c.parent.childMu.RLock()
	defer c.parent.childMu.RUnlock()
	return c.parent.childLoops[name]
}

//brique:covers context.start | code invalid, reason invalid_child
//brique:covers context.stop | code invalid, reason invalid_child
//brique:covers context.restart | code invalid, reason invalid_child
//brique:covers context.start | Each requested child must be a direct child name of the addressed context
//brique:covers context.stop | Each requested child must be a direct child name of the addressed context
//brique:covers context.restart | Each requested child must be a direct child name of the addressed context
//brique:covers context.start | Every error of the control family carries origin control
//brique:covers context.stop | Every error of the control family carries origin control
//brique:covers context.restart | Every error of the control family carries origin control
func TestContextControlContractRejectsMalformedChildren(t *testing.T) {
	c := newControlContract(t, "kid")
	for _, capacity := range []string{"context.start", "context.stop", "context.restart"} {
		for _, params := range []map[string]any{nil, {}, {"child": ""}, {"child": "  "}, {"child": 3}, {"child": []any{}}, {"child": []any{3, " "}}, {"child": map[string]any{"a": 1}}} {
			resp := c.call(capacity, params)
			if resp.Status != circulation.ValueStatusError || resp.Error.Code != circulation.ValueCodeInvalid ||
				resp.Error.Origin != circulation.ValueOriginControl || resp.Error.Details[circulation.KeyReason] != reasonInvalidChild {
				t.Fatalf("%s %v: %#v", capacity, params, resp)
			}
		}
		// A name that is not one path segment is answered per child, never acted on.
		entries := c.results(c.call(capacity, map[string]any{"child": []any{"../kid", "kid/x", ".", "a\\b", ".."}}), false)
		for _, entry := range entries {
			if entry[circulation.KeyOK] != false {
				t.Fatalf("%s accepted %v", capacity, entry)
			}
		}
		if c.child("kid") != nil {
			t.Fatalf("%s acted on a malformed name", capacity)
		}
	}
	resp := c.call("context.explode", map[string]any{"child": "kid"})
	if resp.Error == nil || resp.Error.Code != circulation.ValueCodeInvalid || resp.Error.Details[circulation.KeyReason] != circulation.ValueReasonUnknownCap {
		t.Fatalf("an unknown control: %#v", resp)
	}
}

//brique:covers context.start | Children are processed sequentially and independently, in request order
//brique:covers context.start | The per-child reason is a human-readable text
//brique:covers context.start | The addressed (parent) context must be running when the child is attached
//brique:covers context.start | A child already loaded in memory is reported ok=false (use context.restart).
//brique:covers context.start | A context.json must already exist on disk at <parent_dir>/<child>: context.start never creates it.
//brique:covers context.start | response.status is "ok" only when every requested child started successfully.
//brique:covers context.start | payload.result always lists one entry per requested child, in request order
//brique:covers context.start | code refused, reason child_operation_failed
func TestContextStartContract(t *testing.T) {
	c := newControlContract(t, "a", "b", "c")
	if err := os.MkdirAll(filepath.Join(c.parent.dir, "bare"), 0o755); err != nil {
		t.Fatal(err)
	}
	entries := c.results(c.call("context.start", map[string]any{"child": []any{"b", "bare", "ghost", "a", 7, ""}}), false)
	if got := order(entries); !reflect.DeepEqual(got, []string{"b", "bare", "ghost", "a"}) {
		t.Fatalf("request order (non-string and blank entries of the list are ignored): %v", got)
	}
	if got := outcome(entries); !got["a"] || !got["b"] || got["bare"] || got["ghost"] {
		t.Fatalf("outcome: %v", entries)
	}
	for _, name := range []string{"a", "b"} {
		if kid := c.child(name); kid == nil || kid.State() != shared.ContextRunning {
			t.Fatalf("%s is not running", name)
		}
	}
	if _, err := os.Stat(filepath.Join(c.parent.dir, "bare", briqueContextFilename)); !os.IsNotExist(err) {
		t.Fatal("context.start created a context.json")
	}
	if c.child("bare") != nil || c.child("ghost") != nil {
		t.Fatal("a failed child was registered")
	}

	ok := c.results(c.call("context.start", map[string]any{"child": " c "}), true)
	if !reflect.DeepEqual(ok, []map[string]any{{circulation.KeyChild: "c", circulation.KeyOK: true}}) {
		t.Fatalf("a successful start: %v", ok)
	}
	again := c.results(c.call("context.start", map[string]any{"child": "a"}), false)
	if outcome(again)["a"] {
		t.Fatal("a loaded child was started twice")
	}

	// A parent that is no longer running attaches nothing.
	stopped := newContextLoopHarness(shared.ContextStopping)
	stopped.dir = c.parent.dir
	stopped.frame.CtxId = "/stopped"
	if ok, reason := stopped.controlOneChild(childOpStart, "a"); ok || reason == "" || len(stopped.childLoops) != 0 {
		t.Fatalf("a stopping parent attached a child: %v %q", ok, reason)
	}
}

//brique:covers context.stop | Children are processed sequentially and independently, in request order
//brique:covers context.stop | The per-child reason is a human-readable text
//brique:covers context.stop | Each requested child must already be loaded in memory
//brique:covers context.stop | The stopped child is removed from the parent's in-memory registry together with its whole subtree
//brique:covers context.stop | A stopped child is not recreated. Its name stays in the parent's declared children
//brique:covers context.stop | A context cannot stop itself through this capacity
//brique:covers context.stop | response.status is "ok" only when every requested child stopped successfully.
//brique:covers context.stop | payload.result always lists one entry per requested child, in request order
//brique:covers context.stop | code refused, reason child_operation_failed
func TestContextStopContract(t *testing.T) {
	c := newControlContract(t, "a", "b")
	// "a" has a child of its own.
	writeChildContextFixture(t, filepath.Join(c.parent.dir, "a"), "g")
	descriptor := filepath.Join(c.parent.dir, "a", briqueContextFilename)
	var document map[string]any
	raw, _ := os.ReadFile(descriptor)
	_ = json.Unmarshal(raw, &document)
	document[circulation.KeyBrique].(map[string]any)[configuration.KeyChildList] = []any{"g"}
	writeJSONFile(t, descriptor, document)
	c.results(c.call("context.start", map[string]any{"child": []any{"a", "b"}}), true)
	a := c.child("a")
	a.childMu.RLock()
	g := a.childLoops["g"]
	a.childMu.RUnlock()
	if g == nil || g.State() != shared.ContextRunning {
		t.Fatal("the grandchild is not running")
	}
	before, _ := os.ReadFile(descriptor)

	entries := c.results(c.call("context.stop", map[string]any{"child": []any{"a", "ghost", "a", "parent"}}), false)
	if got := order(entries); !reflect.DeepEqual(got, []string{"a", "ghost", "a", "parent"}) {
		t.Fatalf("order: %v", got)
	}
	if entries[0][circulation.KeyOK] != true || entries[1][circulation.KeyOK] != false || entries[2][circulation.KeyOK] != false || entries[3][circulation.KeyOK] != false {
		t.Fatalf("outcome: %v", entries)
	}
	if c.child("a") != nil || a.State() != shared.ContextStopped || g.State() != shared.ContextStopped {
		t.Fatalf("the stopped subtree: a=%v g=%v", a.State(), g.State())
	}
	if after, _ := os.ReadFile(descriptor); !bytes.Equal(before, after) {
		t.Fatal("stopping a child changed its files")
	}
	if c.parent.State() != shared.ContextRunning || c.child("b") == nil {
		t.Fatal("the parent or the other child stopped")
	}
	c.parent.childMu.RLock()
	declared := append([]string(nil), c.parent.Children...)
	c.parent.childMu.RUnlock()
	if !contains(declared, "a") {
		t.Fatalf("the stopped child left the declared children: %v", declared)
	}
	time.Sleep(50 * time.Millisecond)
	if c.child("a") != nil {
		t.Fatal("a stopped child was recreated")
	}
	c.results(c.call("context.start", map[string]any{"child": "a"}), true)
	c.results(c.call("context.stop", map[string]any{"child": []any{"a", "b"}}), true)
}

func contains(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}

//brique:covers context.restart | Children are processed sequentially and independently, in request order
//brique:covers context.restart | The per-child reason is a human-readable text
//brique:covers context.restart | Each requested child must already be loaded in memory
//brique:covers context.restart | Once the new descriptor is accepted, the old child is stopped first.
//brique:covers context.restart | A context cannot restart itself
//brique:covers context.restart | response.status is "ok" only when every requested child restarted successfully.
//brique:covers context.restart | payload.result always lists one entry per requested child, in request order
//brique:covers context.restart | code refused, reason child_operation_failed
func TestContextRestartContract(t *testing.T) {
	c := newControlContract(t, "a", "b", "idle")
	c.results(c.call("context.start", map[string]any{"child": []any{"a", "b"}}), true)
	oldA, oldB := c.child("a"), c.child("b")

	entries := c.results(c.call("context.restart", map[string]any{"child": []any{"idle", "a", "parent"}}), false)
	if got := outcome(entries); got["idle"] || !got["a"] || got["parent"] || !reflect.DeepEqual(order(entries), []string{"idle", "a", "parent"}) {
		t.Fatalf("restart outcome: %v", entries)
	}
	if c.child("idle") != nil {
		t.Fatal("restart started a child that was not running")
	}
	newA := c.child("a")
	if newA == nil || newA == oldA || oldA.State() != shared.ContextStopped || newA.State() != shared.ContextRunning {
		t.Fatal("restart did not replace the running child")
	}
	c.results(c.call("context.restart", map[string]any{"child": "a"}), true)

	// An accepted descriptor whose Context cannot be built: the old child is stopped and stays stopped.
	writeJSONFile(t, filepath.Join(c.parent.dir, "b", briqueContextFilename), map[string]any{circulation.KeyBrique: map[string]any{
		configuration.KeyContextName: "b", configuration.KeyEngineVersion: shared.EngineBinaryVersion, configuration.KeyCtxVersion: "1",
		configuration.KeyEngineCfg: map[string]any{string(shared.FamilyComm): map[string]any{}},
	}})
	if _, err := LoadContextDescriptor(filepath.Join(c.parent.dir, "b"), "/parent/b"); err != nil {
		t.Skipf("the probe descriptor is refused before the stop: %v", err)
	}
	failed := c.results(c.call("context.restart", map[string]any{"child": "b"}), false)
	if outcome(failed)["b"] || c.child("b") != nil || oldB.State() != shared.ContextStopped {
		t.Fatalf("a restart that cannot build the child: %v, registered=%v, old=%v", failed, c.child("b") != nil, oldB.State())
	}
}

//brique:covers context.start | In a deployed instance (prepared runtime), every wrapper of the child's subtree must belong to the prepared inventory
func TestContextStartContractRefusesAWrapperOutsideThePreparedInventory(t *testing.T) {
	c := newControlContract(t, "kid")
	raw := []byte("{\"format\":\"brique.deployment.wrappers\",\"version\":\"1\",\"platform\":\"linux/arm64\",\"files\":[],\"wrappers\":[]}")
	inventory, err := deployment.ReadPrepared(bytes.NewReader(raw), deployment.Digest(raw), "linux/arm64", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.parent.frame.CtxCommReg.(*junction.ContextCommRegistry).InstallPreparedWrappers(inventory); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(c.parent.dir, "kid", briqueContextFilename)
	var document map[string]any
	content, _ := os.ReadFile(path)
	_ = json.Unmarshal(content, &document)
	engineConfig := document[circulation.KeyBrique].(map[string]any)[configuration.KeyEngineCfg].(map[string]any)
	engineConfig[string(shared.FamilyExecution)].(map[string]any)["wrappers"] = []any{map[string]any{"wrapper_name": "new", "mode": "compiled"}}
	writeJSONFile(t, path, document)
	entries := c.results(c.call("context.start", map[string]any{"child": "kid"}), false)
	if outcome(entries)["kid"] || c.child("kid") != nil {
		t.Fatalf("a wrapper outside the prepared inventory was started: %v", entries)
	}
}

//brique:covers context.start | A caller whose control is restricted to some children
func TestContextStartContractARestrictedCallerIsToldNotFoundAlike(t *testing.T) {
	w := newControlWorld(t)
	w.loop.dir = t.TempDir()
	writeChildContextFixture(t, w.loop.dir, "b") // exists, but pilot may not control it
	_, scope, ok := w.loop.controlRequest(w.restricted(t, "pilot", "context.start", map[string]any{"child": []any{"a", "b"}}))
	if !ok || !scope.refused("b") {
		t.Fatalf("b should be refused: ok=%v", ok)
	}
	in := circulation.Intention{IntentionID: "s1", To: circulation.Address{Context: "/root/ctl", Type: circulation.ValueTypeControl, Cap: "context.start"}, From: circulation.Address{Context: "/root/ctl/w"}}
	w.loop.runChildOpScoped(childOpStart, []string{"a", "b"}, in, scope) // a: permitted, no context.json; b: refused
	resp := w.answer(t)
	results, _ := resp.Error.Details[circulation.KeyResult].([]map[string]any)
	if len(results) != 2 {
		t.Fatalf("results = %#v", resp.Error.Details)
	}
	for _, entry := range results {
		if entry[circulation.KeyOK] != false || entry[circulation.KeyReason] != notFoundReason {
			t.Fatalf("entry %v does not read as plain absence", entry)
		}
	}
	if w.loop.childLoops["b"] != nil {
		t.Fatal("a child the caller may not control was started")
	}
}
