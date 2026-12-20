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
	"fmt"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/security/audit"
	"brique_engine/engine/security/refusal"
)

// deliveryStatus describes acceptance by the next local communication queue.
// It says nothing about execution by the destination family or transmission by
// a physical interface.
type deliveryStatus uint8

const (
	deliveryAccepted deliveryStatus = iota
	deliveryUnavailable
	deliveryStopped
	deliveryInvalid
	// deliveryBusy: the queue of the destination stayed full for the whole wait (review X3-02).
	deliveryBusy
)

type deliveryResult struct {
	Status deliveryStatus
	Target string
	Err    error
}

func (s deliveryStatus) String() string {
	switch s {
	case deliveryAccepted:
		return "accepted"
	case deliveryUnavailable:
		return "unavailable"
	case deliveryStopped:
		return "stopped"
	case deliveryInvalid:
		return "invalid"
	case deliveryBusy:
		return "busy"
	default:
		return "unknown"
	}
}

func (r deliveryResult) accepted() bool {
	return r.Status == deliveryAccepted
}

// reason is what the sender is told of a failed delivery. Nothing of the message reached its destination, so its
// outcome is not_run (review X3-01): no room (busy), Communication stopping, or a destination that cannot take it.
func (r deliveryResult) reason() string {
	switch r.Status {
	case deliveryBusy:
		return circulation.ValueReasonBusy
	case deliveryStopped:
		return circulation.ValueReasonContextStopped
	default:
		return circulation.ValueReasonContextUnreachable
	}
}

func newDeliveryResult(status deliveryStatus, target string, err error) deliveryResult {
	if err == nil && status != deliveryAccepted {
		err = fmt.Errorf("delivery to %s failed", target)
	}
	return deliveryResult{Status: status, Target: target, Err: err}
}

// deliveryForMessage preserves the authority of an existing internal
// delivery. Calls without a source are compatibility entry points for trusted
// local producers and receive this CommLoop's runtime authority.
func (l *CommLoop) deliveryForMessage(message circulation.Message, source ...junction.Delivery) (junction.Delivery, error) {
	if len(source) == 0 {
		if l == nil || l.frame == nil {
			return junction.Delivery{}, fmt.Errorf("communication frame unavailable")
		}
		return l.frame.NewDelivery(message)
	}
	if len(source) != 1 {
		return junction.Delivery{}, fmt.Errorf("exactly one source delivery is required")
	}
	return junction.Forward(source[0], message)
}

func hasExternalAuthority(source ...junction.Delivery) bool {
	if len(source) != 1 {
		return false
	}
	_, external := source[0].ExternalAdmission()
	return external
}

// releaseGrantedEgress lets the intention of a restricted local principal leave for another
// instance when the principal holds send on that peer (SECURITY.md §3.11, D07): it goes on as an
// egress of the instance itself (signed by the instance at the root, its answer delivered back to
// the principal as an ordinary local response). A chain admitted from another instance, a public or
// a local UI admission, an address that is not @ext_<principal>[~<machine>]:/..., or a peer the
// principal does not hold send on is never released.
func (l *CommLoop) releaseGrantedEgress(msg circulation.Message, toCtx string, source junction.Delivery) (junction.Delivery, bool) {
	if l == nil || l.frame == nil || l.frame.CtxCommReg == nil || msg.Kind != circulation.ValueKindIntention {
		return junction.Delivery{}, false
	}
	context, restricted := source.RestrictedLocal()
	if !restricted {
		return junction.Delivery{}, false
	}
	tag, _, ok := parseAtAddress(toCtx)
	if !ok || !strings.HasPrefix(tag, "ext_") {
		return junction.Delivery{}, false
	}
	peer, _, _ := strings.Cut(strings.TrimPrefix(tag, "ext_"), "~")
	provider, ok := l.frame.CtxCommReg.(junction.TrustRuntimeProvider)
	if !ok || provider.TrustRuntime() == nil || !context.AuthorizeSend(provider.TrustRuntime(), peer) {
		return junction.Delivery{}, false
	}
	released, err := l.frame.NewDelivery(msg)
	if err != nil {
		return junction.Delivery{}, false
	}
	return released, true
}

// refuseExternalEgress answers an awaited intention that an admitted external authority, or a
// restricted local principal without send on that peer (SECURITY.md §3.11), tried to send to
// another instance, so it is refused: the canonical refusal goes back to whoever waits
// for it, and the denial is journaled under the principal's name. Without the answer the
// caller would wait for its whole timeout.
func (l *CommLoop) refuseExternalEgress(msg circulation.Message, source junction.Delivery) {
	if l == nil || msg.Kind != circulation.ValueKindIntention {
		return
	}
	if context, external := source.ExternalAdmission(); external {
		context.RecordDenial(l.auditRecorder(), "egress", msg.Intention, audit.LayerTransport, audit.ReasonEgressDenied)
	}
	if !msg.Intention.AwaitResponse {
		return
	}
	l.routeEgress(circulation.Message{Kind: circulation.ValueKindResponse, Response: circulation.Response{
		IntentionID: msg.Intention.IntentionID, To: msg.Intention.From, From: msg.Intention.To,
		Identity: msg.Intention.Identity, Status: circulation.ValueStatusError,
		Error: refusal.CapabilityDenied(circulation.ValueOriginCommunication),
	}})
}

// externalDestinationUnavailable is what an external caller is told when its request could not be handed to its
// destination inside this instance: not why, as for every refusal of an admitted request.
const externalDestinationUnavailable = "external destination is unavailable"

// failExternalDispatch reports that an admitted external request could not be handed to a wrapper. Its caller
// is on another instance. An ordinary failure acknowledgement is addressed to its @ext_ name and the root drops
// every response to such a name that did not go through the signed boundary, so the caller would hear nothing
// until its silence timeout. It is answered through its own request instead, as every other refusal of an
// admitted request is.
func (l *CommLoop) failExternalDispatch(request junction.Delivery, msg circulation.Message, result deliveryResult) {
	if l == nil || result.accepted() {
		return
	}
	if result.Status == deliveryStopped || msg.Kind != circulation.ValueKindIntention || !msg.Intention.AwaitResponse {
		l.reportDeliveryFailure(msg, result)
		return
	}
	detail := fmt.Sprintf("delivery failed: target=%s status=%s", result.Target, result.Status)
	if result.Err != nil {
		detail = result.Err.Error()
	}
	l.sendToTrace(msg, circulation.ValueTraceCommReject, result.reason(), detail)
	l.rejectAdmittedExternal(request, msg, externalDestinationUnavailable, circulation.ReasonDetails(result.reason(), circulation.ValueOutcomeNotRun))
}

// failDelivery reports a message that could not be delivered. When it is a request that an admitted external
// authority sent in (it is the source), its caller is on another instance and is answered through the request;
// otherwise the ordinary failure acknowledgement goes back to whoever sent it.
func (l *CommLoop) failDelivery(msg circulation.Message, result deliveryResult, source ...junction.Delivery) {
	if hasExternalAuthority(source...) {
		l.failExternalDispatch(source[0], msg, result)
		return
	}
	l.reportDeliveryFailure(msg, result)
}
