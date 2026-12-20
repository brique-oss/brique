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
	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
	"fmt"
	"strings"
)

// routeIngress
//
// Functional role (Brique DSL):
// - always:
//   - send trace event "CommIngress"
// - >if: current context is root
//   - call: routeIngressRoot
// - >else:
//   - call: routeIngressLocal
//
//
// Expected Message Fields:
// - Direct in this function:
//   - none.
// - Via delegated routing branches (`routeIngressLocal` / `routeIngressRoot`):
//   - `kind`
//   - `to.context`
//   - `to.type`
//   - `from.context`
//   - authenticated Delivery authority (raw outer ingress is rejected)
//   - `intention.params` (root scattered branch)
//
// Expected Params Keys/values:
// - Direct in this function:
//   - none.
// - Via delegated root scattered branch:
//   - `circulation.KeyScatteredParam` (checked by `isScatteredIntention` / `handleScatteredIngress`)
//
// Produced Response Fields:
// - Valid:
//   - response fields may be emitted indirectly by delegated ingress branches when the inbound or delegated message kind is `circulation.ValueKindResponse`.
// - On error:
//   - error response fields may be emitted indirectly by delegated ingress branches.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Trace:
// - Valid:
//   - one comm-ingress trace is emitted before routing.
//   - delegated branches may emit additional reject traces during ingress validation.
// - On error:
//   - delegated branches may emit reject traces.
//
// Produced Outbound Message:
// - Valid:
//   - delegated branches may relay admitted ingress traffic to local families, control channel, contexts, interfaces, or root egress.
// - On error:
//   - delegated branches may emit trace messages describing rejected ingress traffic.
//
// State/Storage Effects:
// - emits one ingress trace.
// - delegates to root or local ingress routing.
//
// Inputs:
// - receiver `l *CommLoop`.
// - msg: inbound structured message
// - endpoint: ingress origin class (inner/ui/wrapper/outer)
// - ifacename: physical interface name (when relevant)
// - frame.CtxId: runtime context identity for root/local split
//
//
// Outputs:
// - no direct return value; observable outputs are side effects of selected ingress branch and trace emission.
//
//
// Contract:
// - Single ingress entry point for CommLoop routing.
// - No business dispatch here; only variant selection.

func (l *CommLoop) routeIngress(msg circulation.Message, endpoint string, ifacename string, source ...junction.Delivery) {
	var allowed bool
	msg, allowed = l.enforceControlMessageLimit(msg, source...)
	if !allowed {
		l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonPayloadTooLarge, "control message too large; use Matter substance")
		return
	}
	delivery, err := l.deliveryForMessage(msg, source...)
	if err != nil {
		l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidCrypto, err.Error())
		return
	}
	if wrapperName, connection, handle, delegated := delivery.ExternalWrapperReturn(); delegated && msg.Kind == circulation.ValueKindResponse {
		l.sendToTrace(msg, circulation.ValueTraceCommIngress, "", "")
		l.routeExternalWrapperReturn(delivery, wrapperName, connection, handle)
		return
	}
	if wrapperName, delegated := delivery.ExternalWrapperDispatch(); delegated {
		l.sendToTrace(msg, circulation.ValueTraceCommIngress, "", "")
		l.routeExternalWrapperDispatch(delivery, wrapperName, true)
		return
	}
	if hasExternalAuthority(delivery) && l.isScatteredIntention(&msg) {
		l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidCrypto,
			"externally admitted scatter requires authorized derivation")
		return
	}
	l.sendToTrace(msg, circulation.ValueTraceCommIngress, "", "")
	if l.frame != nil && shared.IsRootContext(l.frame.CtxId) {
		l.routeIngressRoot(msg, endpoint, ifacename, delivery)
		return
	}
	l.routeIngressLocal(msg, endpoint, ifacename, delivery)
}

// routeIngressLocal
//
// Functional role (Brique DSL):
// - >sequence:
//   - infer message family type from envelope (intention/response target type)
//   - validate type presence
//   - normalize destination address (UI default + canonical internal ctx id)
//   - >switch by endpoint:
//     - EndpointInnerCtx:
//       - validate privileged wrapper transport (@wrapper_*) against boundary registry
//       - process @ destinations (@ui_ / @ext_) via ownership and boundary rules
//       - otherwise continue to local dispatch
//     - EndpointUI:
//       - stamp from.context as "@ui_<iface>"
//       - process @ destinations or forward to internal target context
//       - otherwise continue to local dispatch
//     - EndpointWrapper:
//       - project wrapper-local from.context into instance namespace
//       - process @ destinations or forward to internal target context
//       - otherwise continue to local dispatch
//   - >if type == control:
//     - allow only from EndpointUI
//     - send to CtrlIn
//   - >if type == user:
//     - forbid on root
//     - send to execution family channel
//   - >else:
//     - send to family channel matching type
//
//
// Expected Message Fields:
// - message fields consumed directly or indirectly:
//   - `kind`
//   - `to.context`
//   - `to.type`
//   - `from.context`
//
// Expected Params Keys/values:
// - none (no `msg.Intention.Params[...]` key consumed directly in this function).
//
// Produced Response Fields:
// - Valid:
//   - response fields may be enqueued to Ctrl, Execution, or family channels when `msg.Kind == circulation.ValueKindResponse`.
// - On error:
//   - none directly; invalid ingress is rejected via trace only.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none beyond delegated reject traces on invalid local ingress branches.
// - On error:
//   - emits reject traces for invalid endpoint use, invalid `@` routing, missing family type, or forbidden root-local user/control branches.
//
// Produced Outbound Message:
// - Valid:
//   - dispatches admitted ingress traffic to control, execution, family, context, wrapper, or UI routes depending on endpoint and destination.
// - On error:
//   - emits trace messages describing rejected local ingress traffic.
//
// State/Storage Effects:
// - mutates message source/destination context fields in place for normalization and endpoint stamping.
// - may block until a control/family/context/interface channel accepts the message or `l.done` closes.
// - may enqueue the message on control/family/context/interface channels.
//
// Inputs:
// - receiver `l *CommLoop`.
// - msg circulation.Message.
// - endpoint: `EndpointInnerCtx | EndpointUI | EndpointWrapper`.
// - ifacename: ingress interface label (for `@ui_` / `@wrapper_` projection).
// - frame: local registry, control channel, family channels.
//
//
// Outputs:
// - no direct return value; observable outputs are forwarding, relay, enqueue, canonicalization/stamping, or reject/trace side effects.
//
//
// Contract:
// - Non-root ingress membrane and shared local dispatcher used by root for local cases.
// - Enforces ownership/boundary invariants before dispatching into Ctrl/Family channels.
// - Nil `frame` is a silent no-op.
// - Missing control/family channels and unresolved local dispatch targets fail closed by dropping the message without emitting a response.

func (l *CommLoop) routeIngressLocal(msg circulation.Message, endpoint string, ifacename string, source ...junction.Delivery) {
	if l.frame == nil {
		return
	}
	if endpoint == EndpointOuterCtx {
		// The only valid outer-context ingress is the root signed-envelope
		// membrane. A raw interface attached to a child context must never be
		// upgraded to that child's local authority.
		l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidCrypto,
			"unprotected external ingress is disabled outside the root security membrane")
		return
	}
	in := &localIngress{l: l, msg: msg, endpoint: endpoint, ifacename: ifacename, source: source}
	if !in.normalize() {
		return
	}
	switch endpoint {
	case EndpointInnerCtx:
		if in.fromInnerContext() {
			return
		}
	case EndpointUI:
		if in.fromUI() {
			return
		}
	case EndpointWrapper:
		if in.fromWrapper() {
			return
		}
	}
	// Interface-addressed messages must not fall through to user execution.
	// Some transports can enter with a non-specialized endpoint string while
	// still carrying a valid @ui_ or @ext_ destination.
	if in.atAddress() {
		if in.msg.Kind == circulation.ValueKindResponse && in.msg.Response.Identity.Kind == "wrapper" && in.msg.Response.From.Context == "" {
			in.msg.Response.From.Context = circulation.ContextID(l.frame.CtxId)
		}
		in.handleAtAddress()
		return
	}
	switch in.t {
	case circulation.ValueTypeControl:
		in.dispatchControl()
	case circulation.ValueTypeUser:
		in.dispatchUser()
	default:
		in.dispatchFamily()
	}
}

// localIngress is one message entering a context through routeIngressLocal: the
// message as it is normalized, where it came from, its type and destination.
type localIngress struct {
	l               *CommLoop
	msg             circulation.Message
	endpoint        string
	ifacename       string
	source          []junction.Delivery
	t               string
	toCtx           string
	originProjected bool
}

func (in *localIngress) reject(reason, text string) {
	in.l.sendToTrace(in.msg, circulation.ValueTraceCommReject, reason, text)
}

func (in *localIngress) atAddress() bool { return len(in.toCtx) > 0 && in.toCtx[0] == '@' }

func (in *localIngress) setToContext(ctx string) {
	switch in.msg.Kind {
	case circulation.ValueKindIntention:
		in.msg.Intention.To.Context = circulation.ContextID(ctx)
	case circulation.ValueKindResponse:
		in.msg.Response.To.Context = circulation.ContextID(ctx)
	}
	in.toCtx = string(msgToContext(&in.msg))
}

// normalize stamps the UI origin, checks the type, gives a UI message without
// destination its owning context, canonicalizes an internal destination, and
// releases a granted external egress. It reports false when the message stops.
func (in *localIngress) normalize() bool {
	l := in.l
	// Stamp the UI origin before validating the message family so a malformed
	// awaited request can still receive its correlated error on the interface
	// that submitted it.
	if in.endpoint == EndpointUI && !hasExternalAuthority(in.source...) {
		stampFromUIContext(&in.msg, in.ifacename)
	}
	in.t = msgType(&in.msg)
	if in.t == "" {
		in.reject(circulation.ValueReasonInvalidMsgType, "missing message type")
		l.sendInvalidMessageTypeAck(&in.msg)
		return false
	}
	in.toCtx = string(msgToContext(&in.msg))
	// UI defaulting: if UI does not provide an explicit destination,
	// treat it as targeting the owning context.
	if in.endpoint == EndpointUI && strings.TrimSpace(in.toCtx) == "" {
		in.setToContext(l.frame.CtxId)
	}
	// Canonicalize internal absolute ids to always start with '/'.
	// (Do not touch @... addresses.)
	if strings.TrimSpace(in.toCtx) != "" && in.toCtx[0] != '@' {
		if canon := canonicalInternalCtxID(in.toCtx); canon != in.toCtx {
			in.setToContext(canon)
		}
	}
	if in.atAddress() && hasExternalAuthority(in.source...) {
		released, sent := l.releaseGrantedEgress(in.msg, in.toCtx, in.source[0])
		if !sent {
			in.reject(circulation.ValueReasonInvalidCrypto,
				"externally authorized delivery cannot cross a physical interface without a dedicated adapter")
			l.refuseExternalEgress(in.msg, in.source[0])
			return false
		}
		in.source = []junction.Delivery{released} // it leaves as an egress of the instance (SECURITY.md §3.11)
		in.originProjected = true                 // the restricted admission already placed its origin in instance space
	}
	return true
}

func (in *localIngress) resolveUIOwner(uiName string) (shared.ContextAddr, bool) {
	l := in.l
	if uiName == "" || l.frame.CtxCommReg == nil {
		return "", false
	}
	if scope := shared.ContextAddr(msgFromContext(&in.msg)); scope != "" {
		ownerID, ok := l.frame.CtxCommReg.ResolveUIInScope(uiName, scope)
		if ok && ownerID != "" {
			return ownerID, true
		}
	}
	ownerID, ok := l.frame.CtxCommReg.ResolveUI(uiName)
	return ownerID, ok && ownerID != ""
}

// handleAtAddress routes an @... destination (interface address): only
// @ui_<name> and @ext_<pubkey> are valid ingress interface targets here;
// @wrapper_* is privileged and handled by fromInnerContext (boundary only).
func (in *localIngress) handleAtAddress() {
	l := in.l
	tag, _, ok := parseAtAddress(in.toCtx)
	switch {
	case !ok:
		in.reject(circulation.ValueReasonInvalidToContextName, "invalid @ address")
	case strings.HasPrefix(tag, "wrapper_"):
		in.reject(circulation.ValueReasonInvalidToContextName, fmt.Sprintf("wrapper transport forbidden at ingress local: %s", in.toCtx))
	case strings.HasPrefix(tag, "ext_"):
		// external destination -> root boundary
		if in.endpoint == EndpointInnerCtx {
			in.reject(circulation.ValueReasonInvalidToContextName, fmt.Sprintf("invalid ext_ ingress on local context: %s", in.toCtx))
			return
		}
		l.forwardToRoot(in.msg, in.source...)
	case strings.HasPrefix(tag, "ui_"):
		in.toUI(strings.TrimPrefix(tag, "ui_"))
	default:
		in.reject(circulation.ValueReasonInvalidToContextName, fmt.Sprintf("invalid @ destination in ingress local: %s", in.toCtx))
	}
}

// toUI delivers to an internal UI, enforcing its ownership.
func (in *localIngress) toUI(uiName string) {
	l := in.l
	if uiName == "" {
		in.reject(circulation.ValueReasonInvalidToContextName, "ui name empty")
		return
	}
	fromNonRootWrapper := in.endpoint == EndpointWrapper && !shared.IsRootContext(l.frame.CtxId)
	ownerID, ok := in.resolveUIOwner(uiName)
	if !ok {
		if fromNonRootWrapper {
			l.forwardToRoot(in.msg, in.source...)
			return
		}
		// no registry info => drop (do not assume ownership)
		in.reject(circulation.ValueReasonInvalidToContextName, fmt.Sprintf("unknown ui name: %s", uiName))
		return
	}
	if shared.ContextAddr(l.frame.CtxId) != ownerID {
		switch {
		case in.endpoint == EndpointInnerCtx:
			in.reject(circulation.ValueReasonInvalidToContextName, fmt.Sprintf("invalid ui ingress: expected owner %s, got %s (to=%s)",
				ownerID, shared.ContextAddr(l.frame.CtxId), in.toCtx))
		case fromNonRootWrapper:
			l.forwardToRoot(in.msg, in.source...)
		default:
			l.forwardToContext(ownerID, in.msg, in.source...)
		}
		return
	}
	// we own it: relay directly to iface (no stamping)
	l.sendToIface(uiName, in.msg)
}

// fromInnerContext handles a message from another context. Only families may
// emit "@wrapper_*" on egress: an inner context may carry it only as a boundary
// forwarding step, delivered by the wrapper's boundary context. It reports true
// when the message was handled.
func (in *localIngress) fromInnerContext() bool {
	if !in.atAddress() {
		return false // for this context: control/user/family below
	}
	if tag, _, ok := parseAtAddress(in.toCtx); ok && strings.HasPrefix(tag, "wrapper_") {
		in.toWrapperTransport(strings.TrimPrefix(tag, "wrapper_"))
		return true
	}
	// InnerCtx may carry @ui_<name> ONLY if it is already routed to the owning context.
	in.handleAtAddress()
	return true
}

// toWrapperTransport delivers a message to a wrapper of which this context is
// the boundary.
func (in *localIngress) toWrapperTransport(wrapperName string) {
	l := in.l
	if wrapperName == "" || l.frame.CtxCommReg == nil {
		in.reject(circulation.ValueReasonInvalidToContextName, fmt.Sprintf("invalid wrapper transport destination: %s", in.toCtx))
		return
	}
	boundaryID, ok := l.frame.CtxCommReg.ResolveWrapperBoundary(wrapperName)
	if !ok || boundaryID == "" {
		in.reject(circulation.ValueReasonInvalidToContextName, fmt.Sprintf("wrapper boundary not found: %s", wrapperName))
		return
	}
	if shared.ContextAddr(l.frame.CtxId) != boundaryID {
		in.reject(circulation.ValueReasonInvalidToContextName,
			fmt.Sprintf("invalid wrapper transport ingress: expected boundary %s, got %s (wrapper=%s, to=%s)",
				boundaryID, shared.ContextAddr(l.frame.CtxId), wrapperName, in.toCtx))
		return
	}
	// Only a `user`-type intention (a capacity call whose owning capacity may
	// live in a different context than this wrapper's owner) can need readiness
	// enforcement here. Responses, and intentions of any other family type
	// (matter, etc., which never go through Execution's capacity registry), are
	// delivered straight to the iface: the destination wrapper is either already
	// alive (a response always targets the wrapper that emitted the original
	// call) or readiness is not this ingress path's concern for that family.
	if in.msg.Kind != circulation.ValueKindIntention || in.msg.Intention.To.Type != circulation.ValueTypeUser {
		_ = l.sendToIface(wrapperName, in.msg)
		return
	}
	// This context is the wrapper's owning boundary. Whether the wrapper process
	// is already running or not (first call comes from a remote context whose own
	// resolveIn skips local readiness for a wrapper it does not own) cannot be
	// assumed here. The to.context is left untouched ("@wrapper_<name>:/<rel>"):
	// Execution's runUserJobAuthorized recognizes this wrapper-transport form on a
	// `user` intention and treats it purely as a readiness-then-relay case; it does
	// NOT resolve a local capacity for it, since the capacity backing this call may
	// be declared in a different context than the one owning this wrapper (that
	// resolution already happened in the caller's own Execution loop).
	execCh, ok := l.frame.LookupFamily(shared.FamilyExecution)
	if !ok || execCh == nil {
		in.reject(circulation.ValueReasonInvalidToContextName, fmt.Sprintf("execution family unavailable for wrapper delivery: %s", wrapperName))
		return
	}
	in.deliver(execCh)
}

// fromUI: a UI may target @ui_<name> or @ext_<pubkey>, or another internal
// context, to which the message is forwarded.
func (in *localIngress) fromUI() bool {
	if in.atAddress() {
		in.handleAtAddress()
		return true
	}
	return in.forwardElsewhere()
}

// forwardElsewhere forwards a message whose destination is another internal
// context; it reports false when the message is for this context.
func (in *localIngress) forwardElsewhere() bool {
	if in.toCtx != "" && shared.ContextAddr(in.toCtx) != shared.ContextAddr(in.l.frame.CtxId) {
		in.l.forwardToContext(shared.ContextAddr(in.toCtx), in.msg, in.source...)
		return true
	}
	return false
}

// fromWrapper projects the wrapper-local origin into instance space, then
// routes an interface address or another context.
func (in *localIngress) fromWrapper() bool {
	l := in.l
	if !hasExternalAuthority(in.source...) && !in.originProjected {
		in.projectWrapperOrigin()
	}
	if !in.atAddress() {
		return in.forwardElsewhere()
	}
	// Wrapper may target @ui_<name> or @ext_<pubkey>.
	tag, _, ok := parseAtAddress(in.toCtx)
	if ok && strings.HasPrefix(tag, "ui_") && !shared.IsRootContext(l.frame.CtxId) {
		ownerID, owned := in.resolveUIOwner(strings.TrimPrefix(tag, "ui_"))
		if !owned {
			l.forwardToRoot(in.msg, in.source...)
			return true
		}
		if shared.ContextAddr(l.frame.CtxId) != ownerID {
			l.forwardToContext(ownerID, in.msg, in.source...)
			return true
		}
	}
	l.routeEgressLocal(in.msg, in.source...)
	return true
}

// projectWrapperOrigin prepends the boundary context to from.context. The
// wrapper_ready family of signals (execution type, to this context) is stamped
// with the wrapper transport address instead.
func (in *localIngress) projectWrapperOrigin() {
	ctxID := in.l.frame.CtxId
	project := func(from circulation.ContextID) circulation.ContextID {
		if from == "" {
			return circulation.ContextID(ctxID)
		}
		return circulation.ContextID(ctxID + "/" + string(from))
	}
	switch in.msg.Kind {
	case circulation.ValueKindIntention:
		if in.msg.Intention.To.Type == circulation.ValueTypeExecution && string(in.msg.Intention.To.Context) == ctxID {
			in.msg.Intention.From.Context = circulation.ContextID("@wrapper_" + in.ifacename)
		} else {
			in.msg.Intention.From.Context = project(in.msg.Intention.From.Context)
		}
	case circulation.ValueKindResponse:
		in.msg.Response.From.Context = project(in.msg.Response.From.Context)
	}
}

// deliver hands the message to a family or control channel, or gives up when
// the loop stops.
func (in *localIngress) deliver(ch chan<- junction.Delivery) {
	delivery, err := in.l.deliveryForMessage(in.msg, in.source...)
	if err != nil {
		in.reject(circulation.ValueReasonInvalidCrypto, err.Error())
		return
	}
	select {
	case ch <- delivery:
	case <-in.l.done:
	}
}

// dispatchControl accepts control from UI or wrapper endpoints directly, or
// from inner-context forwarding when the original source is a UI (from.context
// starts with "@ui_") or a wrapper (identity.kind == "wrapper", e.g. a wrapper
// boundary context forwarding a control intention on behalf of its own wrapper
// to a different target context, as MCP does for context.start/restart).
// outerCtx (cross-instance) remains refused: another Brique instance must not be
// able to start/restart/stop contexts on this one.
func (in *localIngress) dispatchControl() {
	l := in.l
	fromCtx := ""
	fromWrapper := false
	if in.msg.Kind == circulation.ValueKindIntention {
		fromCtx = string(in.msg.Intention.From.Context)
		fromWrapper = in.msg.Intention.Identity.Kind == "wrapper"
	}
	fromUI := strings.HasPrefix(fromCtx, "@ui_")
	allowedDirect := in.endpoint == EndpointUI || in.endpoint == EndpointWrapper
	if !allowedDirect && !(in.endpoint == EndpointInnerCtx && (fromUI || fromWrapper)) {
		in.reject(circulation.ValueReasonInvalidEndPoint, fmt.Sprintf("invalid endpoint for control message: %s", in.endpoint))
		return
	}
	if l.frame.CtrlIn == nil {
		l.refuseUndeliverable(in.msg, "control", "context control is not available")
		return
	}
	in.deliver(l.frame.CtrlIn)
}

// dispatchUser hands a user capacity call to the execution family.
func (in *localIngress) dispatchUser() {
	l := in.l
	if shared.IsRootContext(l.frame.CtxId) {
		// The root declares no user capacity: the call is answered as one to an unknown
		// capacity, as a child context would, so that its sender does not wait for its timeout.
		in.reject(circulation.ValueReasonInvalidCapacityType, "no user capacity available in root")
		l.answerIntentionError(in.msg, circulation.ValueCodeNotFound, circulation.ValueReasonUnknownCap, "capacity is unknown")
		return
	}
	execCh, ok := l.frame.LookupFamily(shared.FamilyExecution)
	if !ok || execCh == nil {
		l.refuseUndeliverable(in.msg, string(shared.FamilyExecution), "the execution family is not running")
		return
	}
	in.deliver(execCh)
}

// dispatchFamily hands a family message to the family of its type.
func (in *localIngress) dispatchFamily() {
	l, t := in.l, in.t
	famCh, ok := l.frame.LookupFamily(shared.FamilyName(t))
	if ok && famCh != nil {
		in.deliver(famCh)
		return
	}
	if knownFamily(t) {
		l.refuseUndeliverable(in.msg, t, "the "+t+" family is not running")
		return
	}
	// A type no family has: an error of the sender (review X3-06).
	in.reject(circulation.ValueReasonInvalidMsgType, fmt.Sprintf("no family for type %q", t))
	if in.msg.Kind == circulation.ValueKindIntention && in.msg.Intention.AwaitResponse {
		l.answerIntentionDetails(in.msg, circulation.ValueCodeInvalid,
			circulation.ReasonDetails(circulation.ValueReasonInvalidMsgType, circulation.ValueOutcomeNotRun), fmt.Sprintf("no family for type %q", t))
	}
}

// routeIngressRoot
//
// Functional role (Brique DSL):
// - >switch by endpoint:
//   - EndpointOuterCtx:
//     - reject raw application messages; signed envelopes enter through the
//       dedicated verified membrane as authenticated Deliveries
//   - EndpointWrapper:
//     - reject (wrapper ingress forbidden at root)
//   - EndpointUI:
//     - canonicalize internal destination id
//     - >if to.context is @ext_*: route through root egress boundary
//     - >if to.context is @ui_*: delegate to local ingress
//     - >if destination is root:
//       - optional scattered fan-out
//       - delegate to local ingress
//     - >else: forward to target internal context
//   - EndpointInnerCtx:
//     - >if destination is root:
//       - optional scattered fan-out
//       - delegate to local ingress
//     - >if to.context is @ext_*: route through root egress boundary
//     - >if to.context is @ui_*: delegate to local ingress
//     - >else internal ctx != root: no relay (drop silently by contract)
//
//
// Expected Message Fields:
// - message fields consumed directly or indirectly:
//   - `kind`
//   - `to.context`
//   - `to.cap`
//   - `to.type`
//   - `from.context`
//   - authenticated Delivery authority
//   - `intention.params`
//
// Expected Params Keys/values:
// - params keys consumed indirectly in root scattered branch:
//   - `circulation.KeyScatteredParam`
//
// Produced Response Fields:
// - Valid:
//   - scatter ack responses may be emitted indirectly.
//   - response fields may be enqueued locally or forwarded to contexts/interfaces when the admitted message kind is `circulation.ValueKindResponse`.
// - On error:
//   - scatter error acks may be emitted indirectly.
//   - invalid root ingress is otherwise rejected via trace only.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - scatter ack payload keys may be emitted indirectly.
// - On error:
//   - scatter error details may be emitted indirectly.
//
// Produced Trace:
// - Valid:
//   - local ingress delegation, root egress handoff, and scattered fan-out may emit ingress, egress, and reject traces indirectly.
// - On error:
//   - emits reject traces for invalid root ingress endpoint or addressing branches.
//
// Produced Outbound Message:
// - Valid:
//   - forwards admitted root ingress traffic to local families, internal contexts, UI interfaces, root egress, or scatter fan-out paths.
// - On error:
//   - emits trace messages describing rejected root ingress traffic.
//
// State/Storage Effects:
// - mutates message source/destination context fields in place for local root handling.
// - raw external signatures are never inspected here.
// - may trigger root scatter fan-out.
// - may enqueue the message on local family/context/interface channels.
//
// Inputs:
// - receiver `l *CommLoop`.
// - msg circulation.Message.
// - endpoint: `EndpointOuterCtx | EndpointUI | EndpointInnerCtx | EndpointWrapper`.
// - ifacename: interface label when endpoint is interface-based.
// - frame: root registry + boundary resolvers.
//
//
// Outputs:
// - no direct return value; observable outputs are reject/trace, local delegation, context forwarding, root egress handoff, or scattered fan-out side effects.
//
//
// Contract:
// - Root ingress boundary for external trust crossing and instance entry routing.
// - Only root handles external identity verification and ext-name resolution.
// - Nil `frame` is a silent no-op.
// - Inner-context traffic targeting a non-root internal context is intentionally not relayed by root and is dropped silently.

func (l *CommLoop) routeIngressRoot(
	msg circulation.Message,
	endpoint string,
	ifacename string,
	source ...junction.Delivery,
) {
	if l.frame == nil {
		return
	}
	// A non-root context can complete an externally admitted request. Its
	// response reservation must cross the inner-context hop unchanged and is
	// consumed only by the root signed egress adapter.
	if len(source) == 1 && msg.Kind == circulation.ValueKindResponse {
		if _, signedResponse := source[0].ExternalResponse(); signedResponse {
			l.routeSignedExternalResponse(source[0])
			return
		}
	}

	toCtx := string(msgToContext(&msg))

	// -------------------------------------------------
	// 1) Messages coming from outside the instance
	// -------------------------------------------------
	if endpoint == EndpointOuterCtx {
		// Raw circulation.Message is no longer an authenticated inter-instance
		// protocol. External traffic must enter through the signed-envelope
		// adapter, which creates a non-forgeable Delivery after verification.
		l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidCrypto,
			"unprotected external ingress is disabled")
		return
	}

	// -------------------------------------------------
	// 2) Wrapper ingress is forbidden at root
	// -------------------------------------------------
	if endpoint == EndpointWrapper {
		l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidToContextName, "wrapper ingress forbidden at root")
		return
	}

	// -------------------------------------------------
	// 3) Messages coming from UI
	// -------------------------------------------------
	if endpoint == EndpointUI {
		// Root follows the same engine-owned UI origin rule as child contexts.
		// Browser adapters deliberately clear page coordinates before this point;
		// replies are bound to the registered interface, never to a claimed source.
		if !hasExternalAuthority(source...) {
			stampFromUIContext(&msg, ifacename)
		}
		// Canonicalize internal context ids early (UI may send "root/..." without leading '/').
		if strings.TrimSpace(toCtx) != "" && !strings.HasPrefix(toCtx, "@") {
			canon := canonicalInternalCtxID(toCtx)
			if canon != toCtx {
				switch msg.Kind {
				case circulation.ValueKindIntention:
					msg.Intention.To.Context = circulation.ContextID(canon)
				case circulation.ValueKindResponse:
					msg.Response.To.Context = circulation.ContextID(canon)
				}
				toCtx = canon
			}
		}

		// UI → @ext_ or @ui_
		if strings.HasPrefix(toCtx, "@") {
			tag, _, ok := parseAtAddress(toCtx)
			if !ok {
				l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidToContextName, fmt.Sprintf("invalid to context address: %s", toCtx))
				return
			}

			// @ext_ : external boundary
			if strings.HasPrefix(tag, "ext_") {
				l.routeEgressRoot(msg, source...)
				return
			}

			// @ui_ : handled locally (root may own UIs)
			if strings.HasPrefix(tag, "ui_") {
				l.routeIngressLocal(msg, endpoint, ifacename, source...)
				return
			}

			if tag == "local_ui" {
				l.routeEgressRoot(msg, source...)
				return
			}

			l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidToContextName, fmt.Sprintf("invalid @ destination at root ingress: %s", toCtx))
			return
		}

		// UI → root (explicit or implicit): enter local root handling (control/family only)
		if toCtx == shared.RootContextID {
			if l.routeIntentionFileAction(msg, endpoint, source...) {
				return
			}
			// scattered fan-out (root-only)
			if l.isScatteredIntention(&msg) {
				l.handleScatteredIngress(msg, endpoint, ifacename)
				return
			}
			l.routeIngressLocal(msg, endpoint, ifacename, source...)
			return
		}

		l.forwardToContext(shared.ContextAddr(toCtx), msg, source...)
		return
	}

	// -------------------------------------------------
	// 4) Messages coming from inside the instance
	// -------------------------------------------------
	if endpoint == EndpointInnerCtx {

		// Inner → root: enter local root handling (control/family only)
		if toCtx == shared.RootContextID {
			if l.routeIntentionFileAction(msg, endpoint, source...) {
				return
			}
			// scattered fan-out (root-only)
			if l.isScatteredIntention(&msg) {
				l.handleScatteredIngress(msg, endpoint, ifacename)
				return
			}
			l.routeIngressLocal(msg, endpoint, ifacename, source...)
			return
		}

		// Inner → @ui_ or @ext_
		if strings.HasPrefix(toCtx, "@") {
			tag, _, ok := parseAtAddress(toCtx)
			if !ok {
				l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidToContextName, fmt.Sprintf("invalid to context address: %s", toCtx))
				return
			}

			if strings.HasPrefix(tag, "ext_") {
				l.routeEgressRoot(msg, source...)
				return
			}

			// @ui_ : handled locally (root may own UIs)
			if strings.HasPrefix(tag, "ui_") {
				l.routeIngressLocal(msg, endpoint, ifacename, source...)
				return
			}

			if tag == "local_ui" {
				l.routeEgressRoot(msg, source...)
				return
			}

			if tag == "public_web" && msg.Kind == circulation.ValueKindResponse {
				l.routeEgressRoot(msg, source...)
				return
			}

			l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidToContextName, fmt.Sprintf("invalid @ destination from innerCtx at root: %s", toCtx))
			return
		}

		// Inner → internal ctx : root must NOT relay. The sender is told, instead of waiting for its timeout.
		l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonInvalidToContextName, fmt.Sprintf("the root does not relay from an inner context to %s", toCtx))
		if msg.Kind == circulation.ValueKindIntention && msg.Intention.AwaitResponse {
			l.answerIntentionDetails(msg, circulation.ValueCodeInvalid,
				circulation.ReasonDetails(circulation.ValueReasonInvalidToContextName, circulation.ValueOutcomeNotRun), "the root does not relay this destination")
		}
		return
	}
}

// knownFamily tells whether t is the type of a family of a context.
func knownFamily(t string) bool {
	switch shared.FamilyName(t) {
	case shared.FamilyComm, shared.FamilyExecution, shared.FamilyMatter, shared.FamilyTrace, shared.FamilyReflexive:
		return true
	}
	return false
}

// refuseUndeliverable answers an awaited intention whose family is absent or stopped: nothing of it ran, so it may be
// sent again (review X3-06). Every other message is traced only.
func (l *CommLoop) refuseUndeliverable(msg circulation.Message, family, text string) {
	l.sendToTrace(msg, circulation.ValueTraceCommReject, circulation.ValueReasonContextStopped, text)
	if msg.Kind == circulation.ValueKindIntention && msg.Intention.AwaitResponse {
		l.answerIntentionDetails(msg, circulation.ValueCodeUnavailable,
			circulation.ReasonDetails(circulation.ValueReasonContextStopped, circulation.ValueOutcomeNotRun), text)
	}
}
