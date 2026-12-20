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

// comm_restricted_wrapper.go
//
// A wrapper the policy restricts (SECURITY.md §8.2). The
// engine launched it and the per-launch secret proved the connection, so the
// channel authenticates it: every intention it emits is admitted as the local
// principal local.<wrapper> and passes the same doors as a signed external call,
// with the rights the policy gives that principal and no others. A wrapper with no
// entry in the policy keeps the trust of the local authority, exactly as before.

import (
	"errors"
	"fmt"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/security/admission"
	"brique_engine/engine/security/audit"
	"brique_engine/engine/security/limits"
	"brique_engine/engine/security/trust"
)

// wrapperLifecycleCaps are the messages the wrapper libraries send to their own
// boundary context to announce their state. They are protocol, not requests, and
// stay with the local authority even for a restricted wrapper.
var wrapperLifecycleCaps = map[string]bool{"wrapper_ready": true, "wrapper_failed": true}

// restrictedWrapperDelivery decides how an intention from a wrapper is admitted.
// restricted is false when the wrapper is trusted (no local principal for it, or
// a lifecycle message); then the caller proceeds as before. When it is true,
// either delivery is the admitted intention (origin already projected into the
// instance, because an admitted message cannot be rewritten afterwards) or err
// says why it is refused.
func (l *CommLoop) restrictedWrapperDelivery(item IngressItem) (delivery junction.Delivery, restricted bool, err error) {
	if l == nil || l.frame == nil || l.frame.CtxCommReg == nil || item.Endpoint != EndpointWrapper ||
		item.Msg.Kind != circulation.ValueKindIntention {
		return junction.Delivery{}, false, nil
	}
	provider, ok := l.frame.CtxCommReg.(junction.TrustRuntimeProvider)
	if !ok || provider.TrustRuntime() == nil {
		return junction.Delivery{}, false, nil
	}
	runtime := provider.TrustRuntime()
	principalID := trust.LocalPrincipalPrefix + item.IfaceName
	if principalID == trust.LocalUIPrincipalID && runtime.HasDeclaredLocalPrincipal(principalID) {
		return junction.Delivery{}, true, errReservedLocalUIPrincipal
	}
	if !runtime.HasLocalPrincipal(principalID) {
		return junction.Delivery{}, false, nil
	}
	to := item.Msg.Intention.To
	if to.Type == circulation.ValueTypeExecution && string(to.Context) == l.frame.CtxId && wrapperLifecycleCaps[to.Cap] {
		return junction.Delivery{}, false, nil
	}
	// From here the wrapper is restricted: nothing it sends is trusted unless the
	// policy grants it.
	if !item.WrapperConnection.Authenticated() {
		return junction.Delivery{}, true, errWrapperNotAuthenticated
	}
	admitted, admitErr := runtime.AdmitLocal(principalID)
	if admitErr != nil {
		return junction.Delivery{}, true, fmt.Errorf("%w: %w", errWrapperNotAdmitted, admitErr)
	}
	if perSecond, burst, limited := runtime.Active().RateLimit(principalID); limited && !l.rateLimiter().Allow(principalID, limits.Rate{PerSecond: perSecond, Burst: burst}) {
		return junction.Delivery{}, true, errWrapperRateLimited
	}
	message := item.Msg
	projectWrapperOrigin(&message, l.frame.CtxId)
	context, ctxErr := admission.NewRestrictedLocal(admitted, item.IfaceName, message, l.externalReplyTime())
	if ctxErr != nil {
		return junction.Delivery{}, true, fmt.Errorf("%w: %w", errWrapperIntentionInvalid, ctxErr)
	}
	delivery, deliveryErr := junction.AdmitRestrictedLocal(message, context)
	if deliveryErr != nil {
		return junction.Delivery{}, true, fmt.Errorf("%w: %w", errWrapperIntentionInvalid, deliveryErr)
	}
	l.recordProvenance(context)
	return delivery, true, nil
}

// errWrapperRateLimited says a restricted wrapper went over the request budget its policy gives.
var errWrapperRateLimited = errors.New("restricted wrapper is over its request rate")

var errReservedLocalUIPrincipal = errors.New("local.ui is reserved to an authenticated browser bridge")

// errWrapperNotAuthenticated: the connection did not prove the launch secret; errWrapperNotAdmitted: the policy does
// not admit its principal (disabled, or no longer declared); errWrapperIntentionInvalid: its intention cannot be
// admitted as it is (review X3-05).
var (
	errWrapperNotAuthenticated = errors.New("restricted wrapper connection did not prove the launch secret")
	errWrapperNotAdmitted      = errors.New("restricted wrapper is not admitted")
	errWrapperIntentionInvalid = errors.New("restricted wrapper intention is invalid")
)

// projectWrapperOrigin places a wrapper-local origin in instance space, as the
// ingress does for a trusted wrapper.
func projectWrapperOrigin(message *circulation.Message, boundary string) {
	from := string(message.Intention.From.Context)
	if from == "" {
		message.Intention.From.Context = circulation.ContextID(boundary)
		return
	}
	if strings.HasPrefix(from, "@") || strings.HasPrefix(from, "/") {
		// An origin that already names an address is not a wrapper-local path: pin
		// it to the boundary so a restricted wrapper cannot speak for another context.
		message.Intention.From.Context = circulation.ContextID(boundary)
		return
	}
	message.Intention.From.Context = circulation.ContextID(boundary + "/" + from)
}

// refuseRestrictedWrapper traces why a restricted wrapper's intention was refused and journals it with its own reason
// (review X3-05). A wrapper that proved its launch secret is authenticated: when it waits for an answer, it is told
// why, nothing of its intention having run, instead of waiting for its whole timeout. A connection that did not prove
// it gets no answer.
func (l *CommLoop) refuseRestrictedWrapper(item IngressItem, cause error) {
	l.sendToTrace(item.Msg, circulation.ValueTraceCommReject, "restricted_wrapper_refused", cause.Error())
	layer, reason := audit.LayerAuthentication, audit.ReasonWrapperSecret
	var answer *circulation.ResponseProblem
	switch {
	case errors.Is(cause, errWrapperRateLimited):
		layer, reason = audit.LayerTransport, audit.ReasonRateLimited
		answer = &circulation.ResponseProblem{Code: circulation.ValueCodeUnavailable, Message: "request rate exceeded, retry later",
			Details: circulation.BusyDetails()}
	case errors.Is(cause, errReservedLocalUIPrincipal):
		reason = audit.ReasonUnsupported
	case errors.Is(cause, errWrapperNotAdmitted):
		reason = audit.ReasonPrincipalInactive
		answer = &circulation.ResponseProblem{Code: circulation.ValueCodeUnauthorized, Message: "the policy does not admit this wrapper",
			Details: circulation.ReasonDetails(audit.ReasonPrincipalInactive, circulation.ValueOutcomeNotRun)}
	case errors.Is(cause, errWrapperIntentionInvalid):
		reason = audit.ReasonUnsupported
		answer = &circulation.ResponseProblem{Code: circulation.ValueCodeInvalid, Message: "the intention cannot be admitted",
			Details: circulation.ReasonDetails("invalid_intention", circulation.ValueOutcomeNotRun)}
	}
	if answer != nil {
		answer.Origin = circulation.ValueOriginCommunication
		l.answerRestrictedWrapper(item, answer)
	}
	l.auditRecorder().Record(audit.Record{
		Principal: trust.LocalPrincipalPrefix + item.IfaceName, Channel: "wrapper", Layer: layer,
		Reason: reason, Context: string(item.Msg.Intention.To.Context),
		Capacity: item.Msg.Intention.To.Type + "/" + item.Msg.Intention.To.Cap, Intention: item.Msg.Intention.IntentionID,
	})
}

// answerRestrictedWrapper writes the refusal of an awaited intention to the interface of the wrapper that sent it,
// addressed as the wrapper wrote it: it was refused at the boundary, before any routing.
func (l *CommLoop) answerRestrictedWrapper(item IngressItem, problem *circulation.ResponseProblem) {
	if item.Msg.Kind != circulation.ValueKindIntention || !item.Msg.Intention.AwaitResponse {
		return
	}
	runtime := l.ifaces[item.IfaceName]
	if runtime == nil || runtime.Type != EndpointWrapper || runtime.Egress == nil || runtime.State().Status != InterfaceRunning {
		return
	}
	response := circulation.Message{Kind: circulation.ValueKindResponse, Response: circulation.Response{
		IntentionID: item.Msg.Intention.IntentionID, To: item.Msg.Intention.From, From: item.Msg.Intention.To,
		Status: circulation.ValueStatusError, Error: problem,
	}}
	outcome, waited := offer(runtime.Egress, response, runtime.egressWait, l.done)
	runtime.egress.note(outcome, waited)
}

// recordProvenance remembers who an admitted root intention is done for, so the
// trace events of its whole chain say so (D12).
func (l *CommLoop) recordProvenance(context *admission.Context) {
	if l == nil || l.frame == nil || context == nil {
		return
	}
	if provider, ok := l.frame.CtxCommReg.(junction.ProvenanceProvider); ok {
		provider.Provenance().Record(context.RootIntentionID(), context.PrincipalID(), context.ActorID())
	}
}
