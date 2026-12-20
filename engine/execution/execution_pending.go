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

package execution

import (
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

// registerPendingEntry
//
// Functional role (Brique DSL):
// - allocate pending response channel for awaiting intention id.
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
// - allocates and stores one buffered pending channel when registration succeeds.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - intentionID string.
//
//
// Outputs:
// - returns (ch chan circulation.Message, ok bool).
//
//
// Contract:
// - Duplicate or empty ids are rejected.
// - Successful registrations allocate a buffered channel with capacity 1.

func (l *ExecutionLoop) registerPendingEntry(intentionID string, entry *pendingEntry) (ch chan circulation.Message, ok bool) {
	if intentionID == "" {
		return nil, false
	}
	if entry == nil {
		return nil, false
	}

	l.pMu.Lock()
	defer l.pMu.Unlock()
	if _, exists := l.pending[intentionID]; exists {
		return nil, false
	}
	l.pending[intentionID] = entry
	return entry.ch, true
}

// unregisterPending
//
// Functional role (Brique DSL):
// - remove pending waiter for given intention id.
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
// - removes one pending waiter from the in-memory registry.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - intentionID string.
//
//
// Outputs:
// - no direct return value; observable outputs are side effects defined in this function.
//
//
// Contract:
// - Empty ids are ignored.
// - Does not close the removed pending channel.

func (l *ExecutionLoop) unregisterPending(intentionID string) {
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
// - look up pending response channel by intention id.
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
// - acquires and releases the pending-registry read lock.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - intentionID string.
//
//
// Outputs:
// - returns (*pendingEntry, bool).
//
//
// Contract:
// - Lookup is read-only under shared lock.

func (l *ExecutionLoop) lookupPending(intentionID string) (*pendingEntry, bool) {
	l.pMu.RLock()
	defer l.pMu.RUnlock()
	entry, ok := l.pending[intentionID]
	return entry, ok
}

// abandonAllPending
//
// Functional role (Brique DSL):
// - clear all pending response waiters on shutdown path.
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
// - deletes all pending waiters from the in-memory registry.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
//
//
// Outputs:
// - no direct return value; observable outputs are side effects defined in this function.
//
//
// Contract:
// - Shutdown helper; does not close per-pending channels.
// - Pending entries are dropped even if callers are still waiting on their channels.

func (l *ExecutionLoop) abandonAllPending() {
	l.pMu.Lock()
	defer l.pMu.Unlock()
	for k := range l.pending {
		delete(l.pending, k)
	}
}

// routeResponse
//
// Functional role (Brique DSL):
// - resolve the destination of one response without ever blocking.
//
// Contract:
// - Pending waiter delivery takes priority over wrapper transport rewriting.
// - Returns (message, true) when the response must be emitted to Comm
//   (wrapper-backed caller, transport already rewritten); the caller owns the
//   emission so that blocking never happens on the inbox goroutine.
// - Duplicate terminal responses and unresolvable responses are traced as
//   orphans and otherwise discarded.

func (l *ExecutionLoop) routeResponse(msg circulation.Message, source ...junction.Delivery) (circulation.Message, bool) {
	id := strings.TrimSpace(msg.Response.IntentionID)
	if id == "" {
		return circulation.Message{}, false
	}
	// A response carrying this private sidecar belongs to the exact wrapper
	// connection that created the derived call. Comm consumes the sidecar and
	// performs the last-mile projection; Execution must not reinterpret it as
	// a local pending response or derive a route from message-controlled data.
	if len(source) == 1 {
		if _, _, _, wrapperReturn := source[0].ExternalWrapperReturn(); wrapperReturn {
			return msg, true
		}
	}

	// 1) Pending-first: response for an awaiting user job (orchestrator, etc.)
	if entry, ok := l.lookupPending(id); ok && entry != nil {
		if len(source) == 1 {
			if bound, external := source[0].ExternalAdmission(); (external && (entry.admission == nil || entry.admission != bound)) || !source[0].Valid() {
				l.sendToTrace(circulation.ValueKindResponse, id, "", "", circulation.ValueTraceFamilyError)
				return circulation.Message{}, false
			}
		} else if len(source) > 1 {
			l.sendToTrace(circulation.ValueKindResponse, id, "", "", circulation.ValueTraceFamilyError)
			return circulation.Message{}, false
		}
		if entry.deliver(msg) {
			l.sendToTrace(circulation.ValueKindResponse, id, "", "", circulation.ValueTracePendingResponse)
		} else {
			// Response after the terminal one — trace and drop.
			l.sendToTrace(circulation.ValueKindResponse, id, "", "", circulation.ValueTracePendingOrphanId)
		}
		return circulation.Message{}, false
	}
	// An authenticated derived reply has exactly one legal consumer: the
	// pending child call that was bound to its admission. If that waiter timed
	// out or disappeared between ingress validation and routing, fail closed;
	// never reinterpret the reply as wrapper-origin traffic.
	if len(source) == 1 {
		if _, external := source[0].ExternalAdmission(); external {
			l.sendToTrace(circulation.ValueKindResponse, id, "", "", circulation.ValueTracePendingOrphanId)
			return circulation.Message{}, false
		}
	}

	// 2) No pending: likely a response addressed to a wrapper-origin caller.
	// In response, To == original From, so the capability to resolve is resp.To.Cap.
	style, entry, ok := l.resolveResp(msg.Response)
	if !ok {
		// not resolvable => orphan for execution; keep trace.
		l.sendToTrace(circulation.ValueKindResponse, id, "", "", circulation.ValueTracePendingOrphanId)
		return circulation.Message{}, false
	}

	// Only compiled/interpreted callers are wrappers (by registry declaration).
	if style == configuration.ValueConfigStyleCompiled || style == configuration.ValueConfigStyleInterpreted {
		// IMPORTANT:
		// - Introduce @wrapper_ ONLY at this boundary hop (Execution -> Comm).
		// - Do NOT touch resp.From.* (no interface leakage).
		l.rewriteResponseToWrapperTransport(&msg.Response, entry.Wrapper)
		return msg, true
	}

	// 3) Otherwise: orphan (no pending + not a wrapper caller).
	l.sendToTrace(circulation.ValueKindResponse, id, "", "", circulation.ValueTracePendingOrphanId)
	return circulation.Message{}, false
}

// enqueueForward
//
// Contract:
// - Never blocks the caller. Normally queues on the ordered forwarder.
// - If the queue is saturated, falls back to a dedicated goroutine so the
//   response is not lost (ordering is then best effort for that response).

func (l *ExecutionLoop) enqueueForward(delivery junction.Delivery) {
	select {
	case l.fwd <- delivery:
	default:
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			l.emitDeliverySafely(delivery)
		}()
	}
}

// emitDeliverySafely emits one forwarded delivery; a panic costs that delivery only.
func (l *ExecutionLoop) emitDeliverySafely(delivery junction.Delivery) {
	defer shared.Recover(l.tracePanic)
	l.emitDeliveryToComm(delivery)
}

// forwardLoop
//
// Contract:
// - Single consumer of `l.fwd`; emits wrapper-bound responses to Comm in
//   queue order. Exits on loop shutdown.

func (l *ExecutionLoop) forwardLoop() {
	for {
		select {
		case <-l.done:
			return
		case delivery := <-l.fwd:
			l.emitDeliverySafely(delivery)
		}
	}
}
