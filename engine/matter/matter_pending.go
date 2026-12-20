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

import (
	"strings"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

// registerPending
//
// Functional role (Brique DSL):
// - allocate one buffered pending-response channel for an intention id.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - allocates and stores one buffered pending-response channel when registration succeeds.
//
// Inputs:
// - receiver `l *MatterLoop`.
// - intentionID string.
//
//
// Outputs:
//
// - returns (ch chan circulation.Message, ok bool).
//
//
// Contract:
// - Duplicate intention ids are rejected.
// - Successful registrations allocate a buffered channel with capacity 1.
//

func (l *MatterLoop) registerPending(intentionID string) (ch chan circulation.Message, ok bool) {
	if intentionID == "" {
		return nil, false
	}
	ch = make(chan circulation.Message, 1)
	l.pMu.Lock()
	defer l.pMu.Unlock()
	if _, exists := l.pending[intentionID]; exists {
		return nil, false
	}
	l.pending[intentionID] = ch
	return ch, true
}

// unregisterPending
//
// Functional role (Brique DSL):
// - remove one pending-response registration by intention id.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - removes one pending-response registration from the in-memory registry.
//
// Inputs:
// - receiver `l *MatterLoop`.
// - intentionID string.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Empty intention id is ignored.
// - Does not close the removed pending channel.
//

func (l *MatterLoop) unregisterPending(intentionID string) {
	if intentionID == "" {
		return
	}
	l.pMu.Lock()
	delete(l.pending, intentionID)
	l.pMu.Unlock()
}

// lookupPending
//
// Functional role (Brique DSL):
// - look up pending-response channel for one intention id.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - acquires and releases the pending registry read lock.
//
// Inputs:
// - receiver `l *MatterLoop`.
// - intentionID string.
//
//
// Outputs:
//
// - returns (chan circulation.Message, bool).
//
//
// Contract:
// - Read-only lookup under shared lock.
//

func (l *MatterLoop) lookupPending(intentionID string) (chan circulation.Message, bool) {
	l.pMu.RLock()
	defer l.pMu.RUnlock()
	ch, ok := l.pending[intentionID]
	return ch, ok
}

// abandonAllPending
//
// Functional role (Brique DSL):
// - clear all pending-response registrations during shutdown.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - deletes all entries from the in-memory pending registry.
//
// Inputs:
// - receiver `l *MatterLoop`.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Pending channels are forgotten, not closed.
// - Pending entries are dropped even if callers are still waiting on their channels.
//

func (l *MatterLoop) abandonAllPending() {
	l.pMu.Lock()
	defer l.pMu.Unlock()
	for k := range l.pending {
		delete(l.pending, k)
	}
}

// dispatchResponse
//
// Functional role (Brique DSL):
// - route one response message to its waiting pending channel when registered.
//
//
// Expected Message Fields:
// - Fields read directly or via called sub-functions in this file:
//   - `response`
//   - `response.intentionid`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
// - On error:
//   - emits an orphan-response trace when no pending waiter exists for the response id.
//
// Produced Outbound Message:
// - Valid:
//   - none directly; delivery is to an internal pending channel.
// - On error:
//   - emits one orphan-response trace message through junction tracing.
//
// State/Storage Effects:
// - may write one response into a registered pending-response channel.
//
// Inputs:
// - receiver `l *MatterLoop`.
// - msg circulation.Message.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Unknown response ids emit orphan trace; duplicate deliveries are dropped.
// - Delivery to a pending waiter is best effort and non-blocking; a full channel buffer causes silent duplicate drop.
//

func (l *MatterLoop) dispatchResponse(msg circulation.Message) {
	id := msg.Response.IntentionID
	if id == "" {
		return
	}
	ch, ok := l.lookupPending(id)
	if !ok || ch == nil {
		l.sendToTrace(circulation.ValueKindResponse, id, "", "", circulation.ValueTracePendingOrphanId)
		return
	}
	select {
	case ch <- msg:
		// delivered
	default:
		// drop duplicates
	}
}

// runJob
//
// Functional role (Brique DSL):
// - >sequence:
//   - stop early when loop is shutting down
//   - require frame and intention message kind
//   - validate intention id, authorization, and target capability name
//   - resolve capability handler and ensure context dir exists
//   - execute selected capability handler
//
//
// Expected Message Fields:
// - message fields consumed directly:
//   - `kind`
//   - `intention`
//   - `intention.from`
//   - `intention.intentionid`
//   - `intention.to`
//   - `intention.to.cap`
// - intention fields consumed indirectly via `authorize` / `mustContextDirOrErr` / `errorResp`:
//   - `intention.from`
//   - `intention.intentionid`
//   - `intention.to`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - response fields may be emitted indirectly by the selected capability handler.
// - On error:
//   - response.intentionid via `errorResp`.
//   - response.to via `errorResp`.
//   - response.from via `errorResp`.
//   - response.status via `errorResp`.
//   - response.error.origin via `errorResp`.
//   - response.error.code via `errorResp`.
//   - response.error.message via `errorResp`.
//   - response.error.details via `errorResp`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none directly from this function.
// - On error:
//   - `circulation.KeyReason` for missing intention id, missing cap, unknown cap, or missing context dir.
//
// Produced Trace:
// - Valid:
//   - delegated capability handlers may emit family traces, notifications, lease traces, or other matter traces.
// - On error:
//   - emits family-error traces for validation, authorization, capability-resolution, or context-dir failures.
//
// Produced Outbound Message:
// - Valid:
//   - delegated capability handlers may emit matter responses, delegated Comm traffic, notifications, lease messages, and trace messages.
// - On error:
//   - emits one error response to Comm plus the associated trace traffic.
//
// State/Storage Effects:
// - none directly beyond invoking the selected capability handler.
//
// Inputs:
// - receiver `l *MatterLoop`.
// - msg circulation.Message.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Capability dispatch is fail-closed: missing intention id, cap, auth, or context dir all terminate with an error response.
// - Silent no-op when the loop is already stopping/stopped, when `frame` is nil, or when `msg.Kind` is not intention.
//

func (l *MatterLoop) runJob(msg circulation.Message) {
	select {
	case <-l.done:
		return
	default:
	}

	if l.frame == nil || msg.Kind != circulation.ValueKindIntention {
		return
	}
	in := msg.Intention

	if in.IntentionID == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid, map[string]any{circulation.KeyReason: circulation.ValueReasonMissingIntentionID}, "intention_id is required"))
		return
	}

	// Routing and tracing can still read the incoming parameters. Normalize
	// identifiers in the Matter job's own copy, including nested source guards.
	if in.Params != nil {
		in.Params = shared.DeepCloneMap(in.Params)
	}
	if key, bad := invalidObjectIdentifier(in.Params); bad {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid, map[string]any{circulation.KeyReason: "invalid_identifier", "param": key}, "identifier must be a single name"))
		return
	}
	msg.Intention = in

	// Authorization is decided at admission (Comm ingress, engine/SECURITY.md) and, for a lease,
	// by the lease itself; the loop does not decide it again (review X7-14).

	cap := strings.TrimSpace(in.To.Cap)
	if cap == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid, map[string]any{circulation.KeyReason: circulation.ValueReasonMissingCapName}, "capacity name is required"))
		return
	}

	h, ok := l.caps[cap]
	if !ok || h == nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeNotFound, map[string]any{circulation.KeyReason: circulation.ValueReasonUnknownCap}, "capacity is unknown"))
		return
	}

	ctxDir, ok := l.mustContextDirOrErr(in)
	if !ok || ctxDir == "" {
		return
	}

	if cause, quarantined := l.quarantineCause(in); quarantined {
		l.emitResponseError(errorResp(in, circulation.ValueCodeUnavailable, map[string]any{circulation.KeyReason: circulation.ValueReasonMatterQuarantined},
			"this Matter is quarantined: its transaction journal could not be recovered at start ("+cause+"); repair it, then restart the context"))
		return
	}

	// execute handler
	h(l, msg)
}

// awaitResponseChan
//
// Functional role (Brique DSL):
// - wait for one pending response until done, timeout, or channel close.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - waits on the pending-response channel and timer.
//
// Inputs:
// - receiver `l *MatterLoop`.
// - ch chan circulation.Message, timeout time.Duration.
//
//
// Outputs:
//
// - returns (circulation.Message, bool).
//
//
// Contract:
// - Returns `false` on shutdown, timeout, or closed pending channel.
// - Caller is responsible for unregistering the pending waiter after return.
//

func (l *MatterLoop) awaitResponseChan(ch chan circulation.Message, timeout time.Duration) (circulation.Message, bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-l.done:
		return circulation.Message{}, false
	case <-timer.C:
		return circulation.Message{}, false
	case msg, ok := <-ch:
		if !ok {
			return circulation.Message{}, false
		}
		return msg, true
	}
}

// dispatchWaitViaComm
//
// Functional role (Brique DSL):
// - >sequence:
//   - require intention message kind and intention id
//   - register pending waiter with bounded timeout
//   - rewrite `from` address to current MatterLoop context before dispatch
//   - emit message through Comm
//   - await response and restore original `response.to` on success
//
//
// Expected Message Fields:
// - message fields consumed directly:
//   - `intention`
//   - `intention.from`
//   - `intention.intentionid`
//   - `kind`
// - response fields consumed indirectly via `awaitResponseChan` result handling:
//   - `response`
//   - `response.to`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none directly from this function; it returns the received response to the caller.
// - On error:
//   - none directly from this function.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Outbound Message:
// - Valid:
//   - dispatches one rewritten intention to Comm and may return the correlated response to the caller.
// - On error:
//   - none directly from this function.
//
// State/Storage Effects:
// - registers then unregisters a pending wait entry.
// - mutates the outbound intention `from` address before emitting to Comm.
// - waits for one response on the internal pending channel.
//
// Inputs:
// - receiver `l *MatterLoop`.
// - msg circulation.Message, timeout time.Duration.
//
//
// Outputs:
//
// - returns (circulation.Message, bool, string).
//
//
// Contract:
// - Pending registration is always cleaned up before return.
// - The delegated request is emitted once even when the eventual wait times out.
//

func (l *MatterLoop) dispatchWaitViaComm(msg circulation.Message, timeout time.Duration) (circulation.Message, bool, string) {
	if msg.Kind != circulation.ValueKindIntention {
		return circulation.Message{}, false, circulation.ValueReasonInvalidMsgType
	}
	in := msg.Intention
	if in.IntentionID == "" {
		return circulation.Message{}, false, circulation.ValueReasonMissingIntentionID
	}
	if _, externallyBound := l.externalRequest(in.IntentionID); externallyBound {
		// Existing Matter delegation rewrites the root request in place and sends
		// it through wrapper transport. An external chain requires a distinct,
		// capability-authorized child Delivery and an authority-aware wrapper
		// boundary; silently minting local authority here would be escalation.
		return circulation.Message{}, false, circulation.ValueReasonInvalidCrypto
	}

	//if caller doesn't provide a timeout, use a hard default.
	if timeout <= 0 {
		timeout = defaultPendingTimeout
	}

	pch, pok := l.registerPending(in.IntentionID)
	if !pok || pch == nil {
		return circulation.Message{}, false, circulation.ValueReasonPendingRegisterError
	}
	defer l.unregisterPending(in.IntentionID)

	fromSaved := msg.Intention.From
	msg.Intention.From = circulation.Address{
		Context: circulation.ContextID(l.frame.CtxId),
		Version: l.frame.CtxVersion,
		Type:    circulation.ValueTypeMatter,
		Cap:     fromSaved.Cap,
	}

	l.emitToComm(msg)

	resp, ok := l.awaitResponseChan(pch, timeout)
	if !ok {
		return circulation.Message{}, false, circulation.ValueReasonTimeoutWaitingAnswer
	}

	if resp.Kind == circulation.ValueKindResponse {
		resp.Response.To = fromSaved
	}

	return resp, true, ""
}
