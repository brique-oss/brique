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

package comm

import (
	"bytes"
	"testing"
	"time"

	"brique_engine/engine/circulation"
)

// A response to a signed request that the queue toward its peer refused was never sent, and the caller on
// the peer has no other way to learn the outcome: it is offered again until it leaves.
func TestASignedResponseRefusedForAFullPeerQueueIsOfferedAgain(t *testing.T) {
	fixture, loop, request := newSignedExternalTestLoop(t)
	markFixtureRequestDispatched(t, loop, request, fixture.now)
	delivery, _ := beginSignedResponse(t, request, circulation.ValueStatusOK)
	loop.routeSignedExternalResponse(delivery)
	egress := loop.ifaces["secure-peer"].SignedExternalEgress
	first := <-egress
	loop.reportSignedExternalEgressOutcome(signedExternalEgressReport{Item: first, Outcome: InterfaceEgressOutcome{Definitive: true, Err: errSignedPeerQueueFull}})
	select {
	case again := <-egress:
		if !bytes.Equal(again.Envelope, first.Envelope) || again.Purpose != first.Purpose {
			t.Fatal("the response offered again is not the refused one")
		}
		loop.reportSignedExternalEgressOutcome(signedExternalEgressReport{Item: again, Outcome: InterfaceEgressOutcome{Definitive: true, StatusCode: 202}})
	case <-time.After(2 * time.Second):
		t.Fatal("a response refused for a full peer queue was dropped: its caller would wait for the expiry of its request")
	}
	loop.signedExternalMu.Lock()
	left := len(loop.signedExternalPending)
	loop.signedExternalMu.Unlock()
	if left != 0 {
		t.Fatalf("%d responses still pending after the send succeeded", left)
	}
}

// The new offers stop once the window has passed since the first refusal: the response is then dropped.
func TestASignedResponseIsDroppedOnceItsRetryWindowHasPassed(t *testing.T) {
	window, first, maximum := signedResponseRetryWindow, signedResponseRetryFirst, signedResponseRetryMax
	signedResponseRetryWindow, signedResponseRetryFirst, signedResponseRetryMax = 300*time.Millisecond, 10*time.Millisecond, 50*time.Millisecond
	defer func() {
		signedResponseRetryWindow, signedResponseRetryFirst, signedResponseRetryMax = window, first, maximum
	}()

	fixture, loop, request := newSignedExternalTestLoop(t)
	markFixtureRequestDispatched(t, loop, request, fixture.now)
	delivery, _ := beginSignedResponse(t, request, circulation.ValueStatusOK)
	loop.routeSignedExternalResponse(delivery)
	egress := loop.ifaces["secure-peer"].SignedExternalEgress
	started := time.Now()
	offers := 0
	for {
		select {
		case item := <-egress:
			offers++
			loop.reportSignedExternalEgressOutcome(signedExternalEgressReport{Item: item, Outcome: InterfaceEgressOutcome{Definitive: true, Err: errSignedPeerQueueFull}})
			continue
		case <-time.After(500 * time.Millisecond):
		}
		break
	}
	if offers < 3 {
		t.Fatalf("the response was offered %d times within its window", offers)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("the new offers went on for %s, past a window of %s", elapsed, signedResponseRetryWindow)
	}
	loop.signedExternalMu.Lock()
	left := len(loop.signedExternalPending)
	loop.signedExternalMu.Unlock()
	if left != 0 {
		t.Fatalf("%d responses still pending after the window", left)
	}
}
