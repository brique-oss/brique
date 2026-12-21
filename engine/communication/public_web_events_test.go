/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package comm

import (
	"encoding/json"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/security/trust"
	"brique_engine/engine/shared"
)

// A public channel owns Matter subscriptions (engine/SECURITY.md §3.3.1): their events reach it, from the root and
// from a child Context, as its responses do. Any other intention addressed to it is still dropped.
func TestAPublicChannelReceivesTheEventsOfItsSubscriptions(t *testing.T) {
	world := newRestrictedWorld(t)
	world.loop.frame.CtxId = shared.RootContextID
	world.loop.ingress = make(chan *IngressItem, 2)
	world.loop.browserUI = make(map[string]func(circulation.Message) error)
	world.loop.browserPublicUI = make(map[string]browserPublicUIRoute)
	returned := make(chan []byte, 4)
	const channelID = "bpw1_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	sink, err := NewPublicWebSink(PublicWebSinkOptions{
		Loop:         world.loop,
		Admit:        func() (trust.Admission, error) { return world.runtime.AdmitPublicWeb() },
		Deliver:      func(_ string, payload []byte) error { returned <- append([]byte(nil), payload...); return nil },
		NewChannelID: func() (string, error) { return channelID, nil },
		Now:          func() time.Time { return time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sink.Open("agentic"); err != nil {
		t.Fatal(err)
	}
	channel := circulation.ContextID("@public_web:/" + channelID + "/agentic")
	event := func(from circulation.ContextID) circulation.Message {
		return circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
			IntentionID: circulation.NewIntentionID(),
			To:          circulation.Address{Context: channel},
			From:        circulation.Address{Context: from, Type: circulation.ValueTypeMatter, Cap: circulation.ValueCapMatterEvent},
			Params:      map[string]any{circulation.KeyEvent: circulation.ValueEventMatterWritten, circulation.KeyMatterID: "runtime_chat", circulation.KeySubID: "sub_1"},
		}}
	}
	received := func(what string) circulation.Message {
		t.Helper()
		select {
		case payload := <-returned:
			var decoded circulation.Message
			if err := json.Unmarshal(payload, &decoded); err != nil {
				t.Fatal(err)
			}
			return decoded
		default:
			t.Fatalf("%s: the public channel received nothing", what)
		}
		return circulation.Message{}
	}

	world.loop.routeEgressRoot(event("/root"))
	if got := received("event of the root"); got.Intention.From.Cap != circulation.ValueCapMatterEvent || got.Intention.Params[circulation.KeySubID] != "sub_1" {
		t.Fatalf("event of the root = %+v", got)
	}

	ownerIngress := make(chan junction.Delivery, 1)
	world.registry.Register(shared.RootContextID, ownerIngress, "")
	child := &CommLoop{frame: &junction.ContextRegistry{CtxId: "/root/agentic", CtxCommReg: world.registry}, done: make(chan struct{})}
	child.frame.SetLocalAuthority(junction.MustLocalAuthority("context:/root/agentic"))
	child.routeEgress(event("/root/agentic"))
	select {
	case delivery := <-ownerIngress:
		forwarded, _ := delivery.Message()
		world.loop.routeIngress(forwarded, EndpointInnerCtx, "", delivery)
	default:
		t.Fatal("the child Context did not forward its event to the channel owner")
	}
	if got := received("event of a child Context"); got.Intention.From.Context != "/root/agentic" {
		t.Fatalf("event of a child Context = %+v", got)
	}

	// Anything else stays a response-only route: another intention, or an event that does not come from a Context.
	other := event("/root")
	other.Intention.From = circulation.Address{Context: "/root", Type: "agentic", Cap: "pilot.run"}
	world.loop.routeEgressRoot(other)
	world.loop.routeEgressRoot(event("@wrapper_agentic_core_rust:/x"))
	select {
	case payload := <-returned:
		t.Fatalf("the public channel received another intention: %s", payload)
	default:
	}
}
