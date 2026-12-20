/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package comm

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/security/inner"
	"brique_engine/engine/security/pending"
	"brique_engine/engine/security/trust"
	"brique_engine/engine/security/wire"
	"brique_engine/engine/shared"
)

const (
	// defaultExternalSilence is how long a call to a peer may hear nothing before it ends with an error. It was 30
	// minutes: an answer lost on the way (a refusal, a crash of the peer between the work and the reply) kept its
	// caller waiting that long. A callee that works longer than this without answering must send `running`, which
	// renews the wait.
	defaultExternalSilence = 2 * time.Minute
	// maxExternalSilence is the most the registry of awaited answers accepts.
	maxExternalSilence     = 30 * time.Minute
	pendingExternalMaximum = 24 * time.Hour
)

// externalSilence is the silence a call to a peer tolerates: the setting external_call_silence_ms, or the default.
func (l *CommLoop) externalSilence() time.Duration {
	if l == nil || l.cfg.ExternalCallSilenceMs <= 0 {
		return defaultExternalSilence
	}
	if wait := time.Duration(l.cfg.ExternalCallSilenceMs) * time.Millisecond; wait < maxExternalSilence {
		return wait
	}
	return maxExternalSilence
}

// routeSignedExternalIntention is the protected root egress membrane. The
// logical remote path remains in the signed payload; only the peer directory
// selects the physical HTTPS interface and endpoint.
// splitExternalTag splits the tag of an external address, "ext_<principal>" or
// "ext_<principal>~<machine>", into the principal and the machine ("" for the default one).
func splitExternalTag(tag string) (principal, machine string) {
	rest := strings.TrimPrefix(tag, "ext_")
	if index := strings.IndexByte(rest, '~'); index >= 0 {
		return rest[:index], rest[index+1:]
	}
	return rest, ""
}

func (l *CommLoop) routeSignedExternalIntention(message circulation.Message, tag string, routeHint ...string) {
	securityRuntime := l.securityRuntime()
	if securityRuntime == nil || securityRuntime.Pending() == nil || securityRuntime.Signers() == nil || securityRuntime.Signers().Active() == nil {
		l.failSignedExternalIntention(message, "security_runtime_unavailable", "external security runtime is unavailable")
		return
	}
	principalID, machine := splitExternalTag(tag)
	destination, resolveErr := securityRuntime.Destination(principalID, machine, l.externalReplyTime().UTC())
	if principalID == "" || resolveErr != nil {
		l.failSignedExternalIntention(message, "external_peer_unknown", "external peer is not configured")
		return
	}
	peer := destination.Peer
	runtime := l.ifaces[peer.Interface]
	hub := l.signedTransportHub()
	exactRoute := ""
	if len(routeHint) == 1 {
		exactRoute = strings.TrimSpace(routeHint[0])
	}
	exactRouteAvailable := exactRoute != "" && hub != nil && hub.RouteMatches(exactRoute, peer.AudienceInstanceID, destination.Key.KeyID)
	if exactRoute != "" && !exactRouteAvailable {
		l.failSignedExternalIntention(message, "signed_external_route_closed", "the subscription transport generation is no longer active")
		return
	}
	duplexRouteAvailable := hub != nil && hub.HasRoute(peer.AudienceInstanceID, destination.Key.KeyID)
	https := runtime != nil && runtime.Driver == "https" && runtime.SignedExternalEgress != nil && runtime.State().Status == InterfaceRunning

	origin := message.Intention.From
	// The origin is where the answer is delivered here, and what the other instance is told is the
	// context the call comes from. A context is both. A user interface element (@ui_main:/panel)
	// is delivered to by its address, and the other instance is told the context that owns the
	// interface, which is the part of this instance that emits the call.
	wireOrigin := string(origin.Context)
	if owner, isUI := l.uiOwner(string(origin.Context)); isUI {
		if owner == "" {
			l.failSignedExternalIntention(message, "invalid_external_origin", "the user interface that emits the intention has no owning context")
			return
		}
		wireOrigin = owner
	} else if !strings.HasPrefix(wireOrigin, "/") {
		wireOrigin = ""
	}
	if wireOrigin == "" || origin.Type == "" {
		l.failSignedExternalIntention(message, "invalid_external_origin", "external intention requires a local origin: a context or a user interface")
		return
	}
	wireMessage := rewriteExternalWireDestination(message)
	wireMessage.Intention.From.Context = circulation.ContextID(wireOrigin)
	if err := inner.ValidateLocalContextPath(string(wireMessage.Intention.To.Context)); err != nil {
		l.failSignedExternalIntention(message, "invalid_external_destination", "external destination path is not canonical")
		return
	}
	// The local identity of the caller becomes the signed actor when it is a
	// canonical identifier; the legacy inner field never crosses the membrane.
	actor := actorFromIdentity(wireMessage.Intention.Identity)
	wireMessage.Intention.Identity = circulation.Identity{}
	duplex := exactRouteAvailable || duplexRouteAvailable && actor == trust.ReservedUIActorID
	if !duplex && !https {
		l.failSignedExternalIntention(message, "signed_external_interface_unavailable", "protected external interface is unavailable")
		return
	}
	if correlation := wireMessage.Intention.Correlation; correlation != nil && correlation.RootIntentionID == "" && correlation.ParentIntentionID == "" {
		wireMessage.Intention.Correlation = nil
	}
	payload, err := json.Marshal(wireMessage)
	if err != nil {
		l.failSignedExternalIntention(message, "signed_external_serialization_failed", "external intention serialization failed")
		return
	}
	now := l.externalReplyTime().UTC()
	// The peer's policy decides: a peer that requires sealed content is sealed to, with its
	// key from the signed policy, and its answer must come back sealed too.
	var sealTo *wire.Recipient
	responseMode := wire.ContentModeClear
	if securityRuntime.Trust().Active().PeerRequiresSeal(principalID) {
		// Sealed to the most recent key of the machine the message goes to, which is the one machine
		// that holds its private half.
		sealTo = &wire.Recipient{KeyID: destination.Key.KeyID, PublicKey: destination.Key.PublicKey}
		responseMode = wire.ContentModeHPKE
	}
	ctx, cancel := context.WithTimeout(context.Background(), signedExternalSignTimeout)
	built, err := wire.BuildClearIntention(ctx, securityRuntime.Signers().Active(), wire.ClearIntention{
		ActorID:            actor,
		AudienceInstanceID: peer.AudienceInstanceID,
		IntentionID:        message.Intention.IntentionID,
		IssuedAt:           now,
		ExpiresAt:          now.Add(wire.MaxLifetime),
		Payload:            payload,
		Seal:               sealTo,
	})
	cancel()
	if err != nil {
		l.failSignedExternalIntention(message, "signed_external_signing_failed", "external intention signing failed")
		return
	}

	requestHash := built.SignedEnvelopeHash()
	if message.Intention.AwaitResponse {
		err = securityRuntime.Pending().Register(pending.Request{
			IntentionID:         message.Intention.IntentionID,
			RequestHash:         requestHash,
			ExpectedPrincipalID: principalID,
			ExpectedKeyIDs:      destination.Endpoint.KeyIDs,
			Origin:              origin,
			MinimumContentMode:  responseMode,
			SilenceTimeout:      l.externalSilence(),
			AbsoluteDeadline:    now.Add(pendingExternalMaximum),
		}, now)
		if err != nil {
			l.failSignedExternalIntention(message, "pending_external_unavailable", "external response wait could not be registered")
			return
		}
	}

	item := signedExternalEgressItem{
		Key: built.SignedEnvelopeHash(), Endpoint: destination.Endpoint.Target, Envelope: built.Bytes(), Message: message,
		RouteID: exactRoute, RemoteInstanceID: peer.AudienceInstanceID, RemoteKeyID: destination.Key.KeyID,
		Purpose: wire.PurposeIntention, RequestHash: requestHash, AwaitResponse: message.Intention.AwaitResponse,
	}
	if !l.rememberSignedExternal(item) {
		l.cancelPendingExternalIntention(item)
		l.failSignedExternalIntention(message, "signed_external_pending_full", "signed external pending capacity reached")
		return
	}
	if duplex {
		if l.enqueueSignedTransport(item) {
			return
		}
		l.forgetSignedExternal(item.Key, item.Envelope)
		l.cancelPendingExternalIntention(item)
		l.failSignedExternalIntention(message, "signed_external_queue_full", "protected external interface queue is full")
		return
	}
	switch l.offerSignedEgress(runtime, item) {
	case offerAccepted:
		return
	case offerStopped:
		l.forgetSignedExternal(item.Key, item.Envelope)
		l.cancelPendingExternalIntention(item)
		l.failSignedExternalIntention(message, circulation.ValueReasonContextStopped, "communication loop is stopping")
	default:
		l.forgetSignedExternal(item.Key, item.Envelope)
		l.cancelPendingExternalIntention(item)
		l.failSignedExternalIntention(message, "signed_external_queue_full", "protected external interface queue is full")
	}
}

func (l *CommLoop) cancelPendingExternalIntention(item signedExternalEgressItem) {
	if !item.AwaitResponse || item.RequestHash == "" {
		return
	}
	securityRuntime := l.securityRuntime()
	if securityRuntime != nil && securityRuntime.Pending() != nil {
		_, _ = securityRuntime.Pending().Cancel(item.Message.Intention.IntentionID, item.RequestHash)
	}
}

// failSignedExternalIntention answers a signed intention that never reached its peer, or that the peer refused
// definitively: nothing of it ran there (outcome not_run, review X3-01).
func (l *CommLoop) failSignedExternalIntention(request circulation.Message, reason, detail string) {
	l.failSignedExternalIntentionWith(request, reason, circulation.ValueOutcomeNotRun, detail)
}

// failSignedExternalIntentionWith answers a signed intention with its reason and what is known of its outcome.
func (l *CommLoop) failSignedExternalIntentionWith(request circulation.Message, reason, outcome, detail string) {
	l.sendToTrace(request, circulation.ValueTraceCommReject, reason, detail)
	if request.Kind != circulation.ValueKindIntention || !request.Intention.AwaitResponse || request.Intention.From.Context == "" {
		return
	}
	response := circulation.Message{Kind: circulation.ValueKindResponse, Response: circulation.Response{
		IntentionID: request.Intention.IntentionID,
		To:          request.Intention.From,
		From: circulation.Address{
			Context: request.Intention.To.Context,
			Type:    circulation.ValueTypeCommunication,
			Cap:     request.Intention.To.Cap,
		},
		Status: circulation.ValueStatusError,
		Error: &circulation.ResponseProblem{
			Origin: circulation.ValueOriginCommunication, Code: circulation.ValueCodeUnavailable,
			Message: detail, Details: circulation.ReasonDetails(reason, outcome),
		},
	}}
	l.deliverToOrigin(request.Intention.From, response)
}

// uiOwner reports whether address is that of an element of a user interface ("@ui_<name>:/path")
// and, if so, the context that owns the interface ("" when no context does).
func (l *CommLoop) uiOwner(address string) (owner string, isUI bool) {
	tag, _, ok := parseAtAddress(address)
	if !ok || !strings.HasPrefix(tag, "ui_") {
		return "", false
	}
	if l.frame == nil || l.frame.CtxCommReg == nil {
		return "", true
	}
	ownerContext, found := l.frame.CtxCommReg.ResolveUI(strings.TrimPrefix(tag, "ui_"))
	if !found {
		return "", true
	}
	return string(ownerContext), true
}

// deliverToOrigin hands a message to the origin of a call: the context that emitted it, or the
// user interface element, which the ordinary routing of a message addressed to an interface reaches.
func (l *CommLoop) deliverToOrigin(origin circulation.Address, message circulation.Message) {
	if _, isUI := l.uiOwner(string(origin.Context)); isUI {
		l.routeEgress(message)
		return
	}
	l.forwardToContext(shared.ContextAddr(origin.Context), message)
}

func (l *CommLoop) admitSignedExternalResponse(verified *wire.Verified) {
	securityRuntime := l.securityRuntime()
	if securityRuntime == nil || securityRuntime.Pending() == nil {
		l.traceSignedAdmissionReject("security_runtime_unavailable")
		return
	}
	decoded, err := inner.DecodeResponse(verified)
	if err != nil {
		l.traceSignedAdmissionReject("invalid_authenticated_response")
		return
	}
	permit, err := securityRuntime.Pending().BeginResponse(verified, decoded.Status(), l.externalReplyTime().UTC())
	if err != nil {
		l.traceSignedAdmissionReject("pending_response_rejected")
		return
	}
	message := decoded.BindTarget(permit.Origin())
	if l.frame == nil || l.frame.CtxCommReg == nil {
		_ = securityRuntime.Pending().Abort(permit)
		l.traceSignedAdmissionReject("response_destination_unavailable")
		return
	}
	if _, isUI := l.uiOwner(string(permit.Origin().Context)); isUI {
		// The call came from a user interface element: the answer goes where an answer to an
		// interface goes.
		l.routeEgress(message)
		if err := securityRuntime.Pending().Commit(permit, l.externalReplyTime().UTC()); err != nil {
			l.sendToTrace(message, circulation.ValueTraceCommReject, "pending_response_commit_failed", "pending response was delivered but could not be committed")
			return
		}
		l.sendToTrace(message, circulation.ValueTraceCommIngress, "", "")
		return
	}
	channel, found := l.frame.CtxCommReg.ResolveCh(shared.ContextAddr(permit.Origin().Context))
	if !found || channel == nil {
		_ = securityRuntime.Pending().Abort(permit)
		l.sendToTrace(message, circulation.ValueTraceCommReject, circulation.ValueReasonContextUnreachable, "pending response destination is unavailable")
		return
	}
	delivery, err := l.deliveryForMessage(message)
	if err != nil {
		_ = securityRuntime.Pending().Abort(permit)
		l.traceSignedAdmissionReject("invalid_authenticated_response")
		return
	}
	select {
	case channel <- delivery:
		if err := securityRuntime.Pending().Commit(permit, l.externalReplyTime().UTC()); err != nil {
			l.sendToTrace(message, circulation.ValueTraceCommReject, "pending_response_commit_failed", "pending response was delivered but could not be committed")
			return
		}
		l.sendToTrace(message, circulation.ValueTraceCommIngress, "", "")
	case <-l.done:
		_ = securityRuntime.Pending().Abort(permit)
	}
}

func (l *CommLoop) loopPendingExternalExpirations() {
	interval := l.pendingSweepInterval
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-l.done:
			return
		case <-ticker.C:
			l.expirePendingExternalSafely()
		}
	}
}

func (l *CommLoop) drainPendingExternalState() {
	if l == nil || l.frame == nil || !shared.IsRootContext(l.frame.CtxId) {
		return
	}
	securityRuntime := l.securityRuntime()
	if securityRuntime == nil || securityRuntime.Pending() == nil {
		return
	}
	for _, lost := range securityRuntime.Pending().DrainStateLost() {
		l.deliverPendingExternalFailure(lost, true)
	}
}

func (l *CommLoop) deliverPendingExternalFailure(expired pending.Expired, nonBlocking bool) {
	if l == nil || l.frame == nil || l.frame.CtxCommReg == nil {
		return
	}
	_, originIsUI := l.uiOwner(string(expired.Request.Origin.Context))
	channel, found := l.frame.CtxCommReg.ResolveCh(shared.ContextAddr(expired.Request.Origin.Context))
	if !originIsUI && (!found || channel == nil) {
		return
	}
	code := circulation.ValueCodeTimeout
	if expired.Reason == pending.ExpirationShutdown {
		code = circulation.ValueCodeUnavailable
	}
	message := circulation.Message{Kind: circulation.ValueKindResponse, Response: circulation.Response{
		IntentionID: expired.Request.IntentionID,
		To:          expired.Request.Origin,
		From: circulation.Address{
			Context: circulation.ContextID("@ext_" + expired.Request.ExpectedPrincipalID),
			Type:    circulation.ValueTypeCommunication,
		},
		Status: circulation.ValueStatusError,
		Error: &circulation.ResponseProblem{
			Origin: circulation.ValueOriginCommunication, Code: code,
			Message: fmt.Sprintf("external response wait ended: %s", expired.Reason),
			// The intention was sent: the peer may have run it (review X3-01).
			Details: circulation.ReasonDetails(string(expired.Reason), circulation.ValueOutcomeUnknown),
		},
	}}
	if originIsUI {
		l.routeEgress(message)
		return
	}
	delivery, err := l.deliveryForMessage(message)
	if err != nil {
		return
	}
	if nonBlocking {
		select {
		case channel <- delivery:
		default:
		}
		return
	}
	select {
	case channel <- delivery:
	case <-l.done:
	}
}

var actorIdentityPattern = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)

// actorFromIdentity: only a canonical identifier can be signed as an actor.
func actorFromIdentity(identity circulation.Identity) string {
	if actorIdentityPattern.MatchString(identity.ID) {
		return identity.ID
	}
	return ""
}
