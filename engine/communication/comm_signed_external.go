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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/security/replay"
	securityruntime "brique_engine/engine/security/runtime"
	"brique_engine/engine/security/trust"
	"brique_engine/engine/security/wire"
)

const (
	maxSignedExternalPending  = 4096
	signedExternalSignTimeout = 2 * time.Second
)

func (l *CommLoop) routeSignedExternalResponse(delivery junction.Delivery) bool {
	return l.routeSignedResponse(delivery, true)
}

// routeSignedResponse signs and sends a response to an admitted external request. With record
// false the response is not written to the replay ledger: it answers a request the ledger could
// not reserve (saturated, unavailable, over the principal quota), so a duplicate of it is a new
// request again.
func (l *CommLoop) routeSignedResponse(delivery junction.Delivery, record bool) bool {
	message, valid := delivery.Message()
	reservation, externalResponse := delivery.ExternalResponse()
	if !valid || !externalResponse || message.Kind != circulation.ValueKindResponse {
		l.abortSignedExternal(message, reservation, "invalid external response delivery")
		return false
	}
	securityRuntime := l.securityRuntime()
	if securityRuntime == nil || (reservation.ContentMode() != wire.ContentModeClear && reservation.ContentMode() != wire.ContentModeHPKE) {
		l.abortSignedExternal(message, reservation, "external response security context is unavailable")
		return false
	}
	// An open browser route carries the answer back on the authenticated session.
	signingKeyID, _ := reservation.SealTo()
	peer, machine, found := externalResponseDestination(securityRuntime, reservation.PrincipalID(), signingKeyID, reservation.RouteID())
	if !found {
		l.abortSignedExternal(message, reservation, "external peer is not configured")
		return false
	}
	runtime := l.ifaces[peer.Interface]

	wireMessage := rewriteExternalWireDestination(message)
	payload, err := json.Marshal(wireMessage)
	if err != nil {
		l.abortSignedExternal(message, reservation, "external response serialization failed")
		return false
	}
	now := l.externalReplyTime().UTC()
	// A request that came sealed is answered sealed, to the key that signed it.
	var sealTo *wire.Recipient
	if reservation.ContentMode() == wire.ContentModeHPKE {
		keyID, publicKey := reservation.SealTo()
		sealTo = &wire.Recipient{KeyID: keyID, PublicKey: publicKey}
	}
	ctx, cancel := context.WithTimeout(context.Background(), signedExternalSignTimeout)
	built, err := wire.BuildClearResponse(ctx, securityRuntime.Signers().Active(), wire.ClearResponse{
		AudienceInstanceID: peer.AudienceInstanceID,
		IntentionID:        reservation.IntentionID(),
		IssuedAt:           now,
		ExpiresAt:          now.Add(wire.MaxLifetime),
		RequestHash:        reservation.RequestHash(),
		Sequence:           reservation.Sequence(),
		Phase:              reservation.Phase(),
		Payload:            payload,
		Seal:               sealTo,
	})
	cancel()
	if err != nil {
		l.abortSignedExternal(message, reservation, "external response signing failed")
		return false
	}
	item := signedExternalEgressItem{
		Key: built.SignedEnvelopeHash(), Endpoint: machine.Target, RouteID: reservation.RouteID(),
		RemoteInstanceID: peer.AudienceInstanceID, RemoteKeyID: signingKeyID,
		Envelope: built.Bytes(), Message: message, Purpose: wire.PurposeResponse, Interface: peer.Interface,
	}
	replayKey := replay.Key{
		AudienceInstanceID: securityRuntime.InstanceID(),
		PrincipalID:        reservation.PrincipalID(),
		IntentionID:        reservation.IntentionID(),
	}
	switch {
	case !record:
	case reservation.Phase() == wire.ResponsePhaseRunning:
		err = securityRuntime.Replay().RecordRunning(replayKey, reservation.RequestHash(), item.Envelope)
	case reservation.Phase() == wire.ResponsePhaseFinal:
		if reservation.Status() == circulation.ValueStatusError {
			err = securityRuntime.Replay().Reject(replayKey, reservation.RequestHash(), item.Envelope)
		} else {
			err = securityRuntime.Replay().Complete(replayKey, reservation.RequestHash(), item.Envelope)
		}
	default:
		err = fmt.Errorf("invalid response phase")
	}
	if errors.Is(err, replay.ErrNotCached) {
		// Recorded without its envelope (the response cache is full): the answer is sent all the
		// same, the work it reports is done (A2-02).
		l.sendToTrace(message, circulation.ValueTraceCommDrop, "response_not_cached", "the response cache is full: sent without a cached copy")
		err = nil
	}
	if err != nil {
		l.abortSignedExternal(message, reservation, "external response replay persistence failed")
		return false
	}
	if err := reservation.Commit(); err != nil {
		l.sendToTrace(message, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidCrypto, "external response reservation commit failed")
		return true
	}
	if item.RouteID != "" {
		hub := l.signedTransportHub()
		if hub == nil || !hub.RouteMatches(item.RouteID, item.RemoteInstanceID, signingKeyID) {
			l.sendToTrace(message, circulation.ValueTraceCommReject, "signed_external_interface_unavailable", "authenticated response route is unavailable; exact response remains cached")
			return true
		}
	} else if runtime == nil || runtime.Driver != "https" || runtime.SignedExternalEgress == nil || runtime.State().Status != InterfaceRunning {
		l.sendToTrace(message, circulation.ValueTraceCommReject, "signed_external_interface_unavailable", "protected external interface is unavailable; exact response remains cached")
		return true
	}
	if !l.rememberSignedExternal(item) {
		l.sendToTrace(message, circulation.ValueTraceCommReject, "signed_external_pending_full", "signed external pending capacity reached")
		return true
	}
	if item.RouteID != "" {
		if !l.enqueueSignedTransport(item) {
			l.forgetSignedExternal(item.Key, item.Envelope)
			l.sendToTrace(message, circulation.ValueTraceCommReject, "signed_external_queue_full", "authenticated response route queue is full")
		}
		return true
	}
	switch l.offerSignedEgress(runtime, item) {
	case offerAccepted:
		return true
	case offerStopped:
		l.forgetSignedExternal(item.Key, item.Envelope)
		l.sendToTrace(message, circulation.ValueTraceCommReject, circulation.ValueReasonContextStopped, "communication loop is stopping")
	default:
		l.forgetSignedExternal(item.Key, item.Envelope)
		l.retrySignedResponse(item)
	}
	return true
}

func externalResponseDestination(runtime *securityruntime.Runtime, principalID, keyID, routeID string) (securityruntime.Peer, trust.PeerEndpoint, bool) {
	if routeID != "" {
		audience, ok := runtime.BrowserAudience(principalID, keyID)
		return securityruntime.Peer{AudienceInstanceID: audience}, trust.PeerEndpoint{}, ok
	}
	return runtime.DestinationOfKey(principalID, keyID)
}

func (l *CommLoop) abortSignedExternal(message circulation.Message, reservation junction.ResponseReservation, detail string) {
	if reservation.Valid() {
		_ = reservation.Abort()
	}
	if l != nil {
		l.sendToTrace(message, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidCrypto, detail)
	}
}

func (l *CommLoop) rememberSignedExternal(item signedExternalEgressItem) bool {
	if l == nil || item.Key == "" || len(item.Envelope) == 0 {
		return false
	}
	l.signedExternalMu.Lock()
	defer l.signedExternalMu.Unlock()
	if l.signedExternalPending == nil {
		l.signedExternalPending = make(map[string]signedExternalEgressItem)
	}
	if _, duplicate := l.signedExternalPending[item.Key]; duplicate || len(l.signedExternalPending) >= maxSignedExternalPending {
		return false
	}
	item.Envelope = append([]byte(nil), item.Envelope...)
	l.signedExternalPending[item.Key] = item
	return true
}

func (l *CommLoop) forgetSignedExternal(key string, envelope []byte) (signedExternalEgressItem, bool) {
	if l == nil || key == "" {
		return signedExternalEgressItem{}, false
	}
	l.signedExternalMu.Lock()
	defer l.signedExternalMu.Unlock()
	item, exists := l.signedExternalPending[key]
	if !exists || !bytes.Equal(item.Envelope, envelope) {
		return signedExternalEgressItem{}, false
	}
	delete(l.signedExternalPending, key)
	return item, true
}

func (l *CommLoop) enqueueSignedExternalEgressOutcome(item signedExternalEgressItem, outcome InterfaceEgressOutcome) {
	if l == nil || l.signedExternalOutcomes == nil {
		return
	}
	select {
	case l.signedExternalOutcomes <- signedExternalEgressReport{Item: item, Outcome: outcome}:
	case <-l.done:
	}
}

func (l *CommLoop) loopSignedExternalEgressOutcomes() {
	for {
		select {
		case <-l.done:
			return
		case report, ok := <-l.signedExternalOutcomes:
			if !ok {
				return
			}
			l.reportSignedExternalEgressOutcomeSafely(report)
		}
	}
}

func (l *CommLoop) reportSignedExternalEgressOutcome(report signedExternalEgressReport) {
	if l == nil {
		return
	}
	if !report.Outcome.Definitive {
		// The send may or may not have arrived: it is forgotten, and nothing resends it (the replay ledger keeps
		// what matters), so keeping the envelope would only fill signedExternalPending until every signed send is
		// refused. A caller waiting for the answer of an intention is told at once that its outcome is unknown,
		// instead of waiting for the silence of the peer (review X3-04).
		item, exists := l.forgetSignedExternal(report.Item.Key, report.Item.Envelope)
		if !exists {
			return
		}
		if item.Purpose == wire.PurposeIntention {
			l.cancelPendingExternalIntention(item)
			l.failSignedExternalIntentionWith(item.Message, reasonDeliveryOutcomeUnknown, circulation.ValueOutcomeUnknown, "signed external delivery outcome is unknown")
			return
		}
		l.sendToTrace(item.Message, circulation.ValueTraceCommDrop, reasonDeliveryOutcomeUnknown, "signed external delivery outcome is unknown")
		return
	}
	item, exists := l.forgetSignedExternal(report.Item.Key, report.Item.Envelope)
	if !exists {
		return
	}
	if report.Outcome.Err == nil {
		return
	}
	if errors.Is(report.Outcome.Err, errSignedPeerQueueFull) {
		// Never sent: too many messages already wait for this peer (interface_https_peers.go). An
		// intention is refused to its caller at once; a response is offered again, since its caller,
		// on the peer, has no other way to learn the outcome.
		if item.Purpose == wire.PurposeIntention {
			l.cancelPendingExternalIntention(item)
			l.failSignedExternalIntention(item.Message, "signed_external_queue_full", "protected external queue for this peer is full")
			return
		}
		l.retrySignedResponse(item)
		return
	}
	if item.Purpose == wire.PurposeIntention {
		l.cancelPendingExternalIntention(item)
		l.failSignedExternalIntention(item.Message, "delivery_rejected", "signed external intention was rejected by the peer")
		return
	}
	// The peer's answer is part of the detail: a response that never arrives is otherwise
	// impossible to tell from one that was never sent.
	l.sendToTrace(item.Message, circulation.ValueTraceCommReject, "delivery_rejected", fmt.Sprintf("signed external response was rejected by the peer: %v", report.Outcome.Err))
}
