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

// Contract tests of matter.subscribe, matter.unsubscribe and matter.subscription.ack
// (engine/matter/capacity/matter.subscribe.json, matter.unsubscribe.json, matter.subscription.ack.json).

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

// matterEvents keeps the Matter events among the emitted Intentions.
func (c *matterContract) matterEvents() []circulation.Intention {
	var events []circulation.Intention
	for _, in := range c.emitted() {
		if _, ok := in.Params[circulation.KeyEvent]; ok {
			events = append(events, in)
		}
	}
	return events
}

// pendingEvents waits for the durable outbox to hold n events (events are
// recorded just after the commit is answered) and returns their ids.
func (c *matterContract) pendingEvents(n int) []string {
	c.t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		c.loop.outboxMu.Lock()
		var ids []string
		for _, event := range c.loop.outbox {
			ids = append(ids, event.EventID)
		}
		c.loop.outboxMu.Unlock()
		if len(ids) == n {
			return ids
		}
		if time.Now().After(deadline) {
			c.t.Fatalf("outbox holds %d events, want %d", len(ids), n)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (c *matterContract) wrappedMatter(id string, running bool) {
	state := junction.ProcUnknown
	if running {
		state = junction.ProcRunning
	}
	c.loop.frame.Wrappers = map[string]*junction.WrapperState{"w1": {ProcState: state}}
	c.loop.frame.CtxCommReg = &mockMatterCommReg{boundary: map[string]shared.ContextAddr{"w1": "/ctx/matter-a/w1"}}
	c.loop.catalogSetMatter(id, CatalogEntry{Brique: map[string]any{circulation.KeyKind: circulation.ValueEntryKindMatter,
		circulation.KeySubstanceMode: circulation.ValueModeWrapper, configuration.KeyWrpName: "w1"}})
}

//brique:covers matter.subscribe | Subscriptions are only supported for matters whose catalog substance mode resolves to brique or wrapper.
//brique:covers matter.subscribe | Brique-mode subscriptions target the caller unless params.target explicitly supplies a complete address.
//brique:covers matter.subscribe | On success, matter.subscribe returns ok=true, the matter_id, the effective sub_id, and the resolved substance_mode.
//brique:covers matter.subscribe | If sub_id is omitted for a brique-mode subscription, the engine mints one
func TestMatterSubscribeContractStoresALocalSubscription(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "one")
	out := c.ok(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "notes"}))
	minted, _ := out[circulation.KeySubID].(string)
	if out[circulation.KeyOK] != true || out[circulation.KeyMatterID] != "notes" || minted == "" ||
		out[circulation.KeySubstanceMode] != circulation.ValueModeBrique {
		t.Fatalf("subscribe: %v", out)
	}
	target := map[string]any{circulation.KeyContext: "/ctx/elsewhere", circulation.KeyType: circulation.ValueTypeUser, circulation.KeyCap: "consume"}
	c.ok(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "notes", circulation.KeySubID: "chosen", circulation.KeyTarget: target}))
	c.emitted()
	c.ok(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: "two"}))
	got := map[string]string{}
	for _, event := range c.matterEvents() {
		got[event.Params[circulation.KeySubID].(string)] = string(event.To.Context)
	}
	if got[minted] != "/ctx/caller" || got["chosen"] != "/ctx/elsewhere" {
		t.Fatalf("event targets %v", got)
	}

	c.loop.catalogSetMatter("odd", CatalogEntry{Brique: map[string]any{circulation.KeyKind: circulation.ValueEntryKindMatter, circulation.KeySubstanceMode: "external"}})
	c.fails(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "odd"}), circulation.ValueCodeRefused, circulation.ValueReasonInvalidMode)
}

//brique:covers matter.subscribe | code invalid, reason "matter id is missing"
//brique:covers matter.subscribe | code invalid or refused, reason "request invalid"
//brique:covers matter.subscribe | code refused, reason "matter id is not in the catalogue"
//brique:covers matter.subscribe | code refused, reason "mode invalid"
//brique:covers matter.subscribe | code refused, reason "wrapper is not running"
func TestMatterSubscribeContractRefusals(t *testing.T) {
	c := newMatterContract(t)
	c.wrappedMatter("wrapped", false) // sets the frame before any loop goroutine reads it
	c.create("notes", "txt", "one")
	c.loop.catalogSetMatter("odd", CatalogEntry{Brique: map[string]any{circulation.KeyKind: circulation.ValueEntryKindMatter, circulation.KeySubstanceMode: "external"}})
	c.fails(c.call("matter.subscribe", map[string]any{}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterID)
	c.fails(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "ghost"}), circulation.ValueCodeRefused, circulation.ValueReasonMatterNotInCatalog)
	c.fails(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "odd"}), circulation.ValueCodeRefused, circulation.ValueReasonInvalidMode)
	c.fails(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "wrapped"}), circulation.ValueCodeRefused, circulation.ValueReasonWrapperNotRunning)
	c.fails(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyTarget: "somewhere"}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyTarget: map[string]any{circulation.KeyContext: "/ctx/x"}}),
		circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	if subs := c.loop.listSubs("notes"); len(subs) != 0 {
		t.Fatalf("a refused subscription was stored: %v", subs)
	}
}

//brique:covers matter.subscribe | Durable delivery is at-least-once, ordered per subscription, and requires matter.subscription.ack
//brique:covers matter.subscription.ack | Delivery is at-least-once; consumers deduplicate with event_id.
//brique:covers matter.subscription.ack | Events remain ordered per subscription.
//brique:covers matter.subscription.ack | Repeated acknowledgements are successful idempotent no-ops.
//brique:covers matter.subscription.ack | code invalid, reason "request invalid"
func TestMatterSubscriptionAckContractAcknowledgesDurableEventsInOrder(t *testing.T) {
	c := newMatterContract(t)
	c.createFramed("log", "txt", circulation.ValueFramingLines, "")
	c.ok(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "log", circulation.KeySubID: "durable", circulation.KeyDurable: true}))
	c.emitted()
	for _, line := range []string{"one\n", "two\n", "three\n"} {
		c.ok(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: line}))
	}
	// One event is in flight per subscription; its acknowledgement releases the next one.
	pending := c.pendingEvents(3)
	var ids []string
	var last int64
	for step := 0; step < 3; step++ {
		events := c.matterEvents()
		if len(events) != 1 {
			t.Fatalf("step %d: %d events in flight, want 1", step, len(events))
		}
		id, _ := events[0].Params[circulation.KeyEventId].(string)
		revision, _ := events[0].Params[circulation.KeyRevision].(int64)
		if id == "" || revision <= last {
			t.Fatalf("event out of order or without event_id: %v", events[0].Params)
		}
		if id != pending[step] {
			t.Fatalf("step %d delivers %s, the outbox head is %s", step, id, pending[step])
		}
		ids, last = append(ids, id), revision
		out := c.ok(c.call("matter.subscription.ack", map[string]any{circulation.KeySubID: "durable", circulation.KeyEventId: id}))
		if out[circulation.KeyRemoved] != true {
			t.Fatalf("ack %d: %v", step, out)
		}
		c.pendingEvents(2 - step)
		if step == 0 {
			again := c.ok(c.call("matter.subscription.ack", map[string]any{circulation.KeySubID: "durable", circulation.KeyEventId: id}))
			if again[circulation.KeyOK] != true || again[circulation.KeyRemoved] != false {
				t.Fatalf("repeated ack: %v", again)
			}
			c.pendingEvents(2)
		}
	}
	c.fails(c.call("matter.subscription.ack", map[string]any{circulation.KeySubID: "durable"}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.subscription.ack", map[string]any{circulation.KeyEventId: ids[1]}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
}

//brique:covers matter.unsubscribe | Unsubscription first resolves the matter through the runtime catalog
//brique:covers matter.unsubscribe | Local brique-mode unsubscription is idempotent at the payload level
//brique:covers matter.unsubscribe | On success, matter.unsubscribe returns ok=true, the matter_id, the sub_id, and the resolved substance_mode.
//brique:covers matter.unsubscribe | For local brique-mode unsubscription, removed reports whether a subscription entry was actually deleted.
//brique:covers matter.unsubscribe | code invalid, reason "matter id is missing" or "request invalid"
//brique:covers matter.unsubscribe | code refused, reason "matter id is not in the catalogue"
//brique:covers matter.unsubscribe | code refused, reason "wrapper is not running"
func TestMatterUnsubscribeContractRemovesOnceAndRefusesMalformedCalls(t *testing.T) {
	c := newMatterContract(t)
	c.wrappedMatter("wrapped", false) // sets the frame before any loop goroutine reads it
	c.create("notes", "txt", "one")
	c.ok(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "notes", circulation.KeySubID: "s"}))
	out := c.ok(c.call("matter.unsubscribe", map[string]any{circulation.KeyMatterID: "notes", circulation.KeySubID: "s"}))
	if out[circulation.KeyOK] != true || out[circulation.KeyMatterID] != "notes" || out[circulation.KeySubID] != "s" ||
		out[circulation.KeySubstanceMode] != circulation.ValueModeBrique || out[circulation.KeyRemoved] != true {
		t.Fatalf("unsubscribe: %v", out)
	}
	again := c.ok(c.call("matter.unsubscribe", map[string]any{circulation.KeyMatterID: "notes", circulation.KeySubID: "s"}))
	if again[circulation.KeyRemoved] != false {
		t.Fatalf("second unsubscribe: %v", again)
	}
	c.emitted()
	c.ok(c.call("matter.write", map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: "two"}))
	if events := c.matterEvents(); len(events) != 0 {
		t.Fatalf("an unsubscribed caller still receives %v", events)
	}
	c.fails(c.call("matter.unsubscribe", map[string]any{circulation.KeySubID: "s"}), circulation.ValueCodeInvalid, circulation.ValueReasonMissingMatterID)
	c.fails(c.call("matter.unsubscribe", map[string]any{circulation.KeyMatterID: "notes"}), circulation.ValueCodeInvalid, circulation.ValueReasonInvalidRequest)
	c.fails(c.call("matter.unsubscribe", map[string]any{circulation.KeyMatterID: "ghost", circulation.KeySubID: "s"}),
		circulation.ValueCodeRefused, circulation.ValueReasonMatterNotInCatalog)
	c.fails(c.call("matter.unsubscribe", map[string]any{circulation.KeyMatterID: "wrapped", circulation.KeySubID: "s"}),
		circulation.ValueCodeRefused, circulation.ValueReasonWrapperNotRunning)
}

//brique:covers matter.subscribe | code internal, reason "failure during IO operation"
//brique:covers matter.unsubscribe | code internal, reason "failure during IO operation"
//brique:covers matter.subscription.ack | code internal, reason "failure during IO operation"
func TestMatterSubscriptionContractReportsUnpersistableState(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	c := newMatterContract(t)
	c.createFramed("log", "txt", circulation.ValueFramingLines, "")
	c.ok(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "log", circulation.KeySubID: "kept", circulation.KeyDurable: true}))
	c.emitted()
	c.ok(c.call("matter.append", map[string]any{circulation.KeyMatterID: "log", circulation.KeyData: "one\n"}))
	pending := c.pendingEvents(1)
	events := filepath.Join(c.root, matterDirName, matterEventDirName)
	for _, dir := range []string{filepath.Join(events, matterOutboxDirName), events} {
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	}
	c.fails(c.call("matter.subscribe", map[string]any{circulation.KeyMatterID: "log", circulation.KeySubID: "new", circulation.KeyDurable: true}),
		circulation.ValueCodeInternal, circulation.ValueReasonIOFailure)
	c.fails(c.call("matter.subscription.ack", map[string]any{circulation.KeySubID: "kept", circulation.KeyEventId: pending[0]}),
		circulation.ValueCodeInternal, circulation.ValueReasonIOFailure)
	c.fails(c.call("matter.unsubscribe", map[string]any{circulation.KeyMatterID: "log", circulation.KeySubID: "kept"}),
		circulation.ValueCodeInternal, circulation.ValueReasonIOFailure)
}
