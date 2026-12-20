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
	"fmt"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/security/refusal"
	"brique_engine/engine/shared"
)

// emitToComm
//
// Functional role (Brique DSL):
// - emit one message to Comm family channel unless loop is stopping or Comm is unavailable.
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
//   - kind and message fields of `msg` when forwarding to Comm.
// - On error:
//   - none.
//
// State/Storage Effects:
// - may send one message on the Comm family channel.
//
// Inputs:
//
// - msg circulation.Message.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - No buffering or retry beyond a single channel send attempt.
//

func (l *MatterLoop) emitToComm(msg circulation.Message) {
	if msg.Kind == circulation.ValueKindResponse {
		if _, bound := l.externalRequest(msg.Response.IntentionID); bound {
			// An external caller is told "not found", never which kind of absence.
			refusal.Canonicalize(&msg.Response)
		}
	}
	if msg.Kind == circulation.ValueKindIntention {
		if _, bound := l.externalRequest(msg.Intention.IntentionID); bound {
			l.sendToTrace(circulation.ValueKindIntention, msg.Intention.IntentionID, "", "", circulation.ValueTraceFamilyError)
			return
		}
	}
	if msg.Kind == circulation.ValueKindResponse {
		if request, bound := l.externalRequest(msg.Response.IntentionID); bound {
			if !externalMatterResponseMatches(request, msg) {
				l.traceResponseError(msg.Response.IntentionID, circulation.ValueReasonInvalidCrypto, "response does not match its authenticated external request")
				return
			}
			delivery, reservation, err := junction.BindExternalResponse(request, msg)
			if err != nil {
				l.traceResponseError(msg.Response.IntentionID, circulation.ValueReasonInvalidCrypto, err.Error())
				return
			}
			if !l.emitDeliveryToComm(delivery) && reservation.Valid() {
				_ = reservation.Abort()
			}
			return
		}
	}
	if l.frame == nil {
		return
	}
	l.emitDeliveryToComm(l.frame.MustDelivery(msg))
}

func (l *MatterLoop) emitToCommOnRoute(msg circulation.Message, routeID string) bool {
	if l.frame == nil {
		return false
	}
	delivery, err := junction.BindSignedRoute(l.frame.MustDelivery(msg), routeID)
	if err != nil {
		return false
	}
	return l.emitDeliveryToComm(delivery)
}

// answerBusy sends the busy answer of a saturated loop apart from the dispatch loop, which goes on
// reading its inbox while Comm takes the answer: a saturated family must not hold the loop that
// feeds it. Comm never waits without an end on a context (contextOfferWait), so the send ends.
// completion runs after the send, so the answer leaves while the request is still bound.
func (l *MatterLoop) answerBusy(resp circulation.Message, completion func()) {
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		if completion != nil {
			defer completion()
		}
		l.emitResponseError(resp)
	}()
}

func (l *MatterLoop) emitDeliveryToComm(delivery junction.Delivery) bool {
	if l.frame == nil || l.frame.FamIn == nil {
		return false
	}
	commCh := l.frame.FamIn[shared.FamilyComm]
	if commCh == nil {
		return false
	}
	select {
	case commCh <- delivery:
		return true
	case <-l.done:
		return false
	}
}

// traceResponseError
//
// Functional role (Brique DSL):
// - emit Matter family error trace event for one response failure.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Trace:
// - Valid:
//   - emits one matter family-error trace for the forwarded response failure.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - emits one trace message through junction tracing.
// - On error:
//   - none.
//
// State/Storage Effects:
// - emits one error trace.
// - forwards one response message to Comm.
//
// Inputs:
//
// - intentionId string, reason string, userText string.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Trace payload is limited to reason code and composed user text.
//

func (l *MatterLoop) traceResponseError(intentionId string, reason string, userText string) {
	tw := circulation.TraceWire{
		TraceKind:   circulation.ValueTraceFamilyError,
		Family:      circulation.ValueOriginMatter,
		IntentionId: intentionId,
		ReasonCode:  reason,
		UserText:    userText,
	}
	junction.TraceEmit(l.frame, tw)
}

// sendToTrace
//
// Functional role (Brique DSL):
// - emit generic Matter family trace event with correlation ids and message kind.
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
//   - emits one generic matter trace marker for the requested lifecycle/event point.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - emits one trace message through junction tracing.
// - On error:
//   - none.
//
// State/Storage Effects:
// - emits one trace event through junction trace transport.
//
// Inputs:
//
// - msgKind string, intentionId string, parentIntentionId string, rootIntentionId string, traceKind string.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - User text and reason code are left empty by this helper.
//

func (l *MatterLoop) sendToTrace(msgKind string, intentionId string, parentIntentionId string, rootIntentionId string, traceKind string) {
	tw := circulation.TraceWire{
		TraceKind:         traceKind,
		Family:            circulation.ValueOriginMatter,
		IntentionId:       intentionId,
		ParentIntentionId: parentIntentionId,
		RootIntentionId:   rootIntentionId,
		MsgKind:           msgKind,
		ReasonCode:        "",
		UserText:          "",
	}
	junction.TraceEmit(l.frame, tw)
}

// emitResponseError
//
// Functional role (Brique DSL):
// - trace response error details and forward error response to Comm.
//
//
// Expected Message Fields:
// - message fields consumed directly:
//   - `kind`
//   - `response`
//   - `response.error`
//   - `response.error.code`
//   - `response.error.details`
//   - `response.intentionid`
// - response fields consumed indirectly via `emitToComm`:
//   - `response.to`
//   - `response.from`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - response.intentionid
//   - response.to
//   - response.from
//   - response.status
//   - response.error.origin
//   - response.error.code
//   - response.error.message
//   - response.error.details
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
//   - emits one matter family-error trace describing the forwarded error response.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - forwards the error response to Comm.
//   - emits the associated error trace through junction tracing.
// - On error:
//   - none.
//
// State/Storage Effects:
// - emits one error trace.
// - forwards one response message to Comm.
//
// Inputs:
//
// - msg circulation.Message.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Nil `response.error` is converted to internal trace reason before forwarding.
//

func (l *MatterLoop) emitResponseError(msg circulation.Message) {
	if msg.Kind != circulation.ValueKindResponse {
		return
	}
	intentionId := msg.Response.IntentionID

	// Error is a pointer (may be nil)
	reason := ""
	var userText string
	if msg.Response.Error != nil {
		reason = msg.Response.Error.Code
		var parts []string
		if msg.Response.Error.Details != nil {
			for k, v := range msg.Response.Error.Details {
				parts = append(parts, fmt.Sprintf("%s=%v", k, v))
			}
		}
		userText = strings.Join(parts, " | ")
	} else {
		// defensive fallback
		reason = circulation.ValueCodeInternal
		userText = "response error is nil"
	}

	l.traceResponseError(intentionId, reason, userText)
	l.emitToComm(msg)
}

// emitResponseOK
//
// Functional role (Brique DSL):
// - build OK response from intention and emit it through Comm.
//
//
// Expected Message Fields:
// - Fields read directly or via called sub-functions in this file:
//   - `intention.from`
//   - `intention.intentionid`
//   - `intention.to`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - response.intentionid via `okResp`.
//   - response.to via `okResp`.
//   - response.from via `okResp`.
//   - response.status via `okResp`.
//   - response.payload via `okResp`.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - payload keys provided in `payload`, forwarded unchanged.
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
//   - forwards one synthesized ok response to Comm.
// - On error:
//   - none.
//
// State/Storage Effects:
// - forwards one synthesized ok response to Comm.
//
// Inputs:
//
// - in circulation.Intention, payload map[string]any.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Delegates response construction to `okResp`.
//

func (l *MatterLoop) emitResponseOK(in circulation.Intention, payload map[string]any) {
	l.emitToComm(okResp(in, payload))
	l.notifyProjection(in, payload)
}

// okResp
//
// Functional role (Brique DSL):
// - build normalized success response message from one originating intention and payload.
//
//
// Expected Message Fields:
// - Fields read directly or via called sub-functions in this file:
//   - `intention.from`
//   - `intention.intentionid`
//   - `intention.to`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - response.intentionid
//   - response.to
//   - response.from
//   - response.status
//   - response.payload
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - payload keys provided in `payload`, forwarded unchanged.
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
//   - none directly; caller chooses emission.
// - On error:
//   - none.
//
// State/Storage Effects:
// - allocates one response message value.
//
// Inputs:
//
// - in circulation.Intention, payload map[string]any.
//
//
// Outputs:
//
// - returns circulation.Message.
//
//
// Contract:
// - Response swaps `to` and `from` from the originating intention.
//

func okResp(in circulation.Intention, payload map[string]any) circulation.Message {
	return circulation.Message{
		Kind: circulation.ValueKindResponse,
		Response: circulation.Response{
			IntentionID: in.IntentionID,
			To:          in.From,
			From:        in.To,
			Status:      circulation.ValueStatusOK,
			Payload:     payload,
		},
	}
}

// errorResp
//
// Functional role (Brique DSL):
// - build normalized error response message from one originating intention.
//
//
// Expected Message Fields:
// - intention fields consumed directly or indirectly via `errorFor`:
//   - `intention`
//   - `intention.from`
//   - `intention.intentionid`
//   - `intention.to`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - response.intentionid via `errorFor`.
//   - response.to via `errorFor`.
//   - response.from via `errorFor`.
//   - response.status via `errorFor`.
//   - response.error.origin via `errorFor`.
//   - response.error.code via `errorFor`.
//   - response.error.message via `errorFor`.
//   - response.error.details via `errorFor`.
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
// - allocates one response message value.
//
// Inputs:
//
// - in circulation.Intention, code string, details map[string]any, message string.
//
//
// Outputs:
//
// - returns circulation.Message.
//
//
// Contract:
// - Delegates final response assembly to `errorFor`.
//

func errorResp(in circulation.Intention, code string, details map[string]any, message string) circulation.Message {
	return errorFor(circulation.Message{Kind: circulation.ValueKindIntention, Intention: in}, code, details, message)
}

// errorFor
//
// Functional role (Brique DSL):
// - build normalized error response from either an intention or an existing response message.
//
//
// Expected Message Fields:
// - Fields read directly or via called sub-functions in this file:
//   - `intention`
//   - `intention.from`
//   - `intention.intentionid`
//   - `intention.to`
//   - `kind`
//   - `response`
//   - `response.from`
//   - `response.intentionid`
//   - `response.to`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - response.intentionid
//   - response.to
//   - response.from
//   - response.status
//   - response.error.origin
//   - response.error.code
//   - response.error.message
//   - response.error.details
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
// - allocates one response message value.
//
// Inputs:
//
// - msgIn circulation.Message, code string, details map[string]any, message string.
//
//
// Outputs:
//
// - returns circulation.Message.
//
//
// Contract:
// - Unknown input kinds produce a best-effort response with empty routing fields.
//

func errorFor(msgIn circulation.Message, code string, details map[string]any, message string) circulation.Message {
	var (
		id   string
		to   circulation.Address
		from circulation.Address
	)
	switch msgIn.Kind {
	case circulation.ValueKindIntention:
		id = msgIn.Intention.IntentionID
		to = msgIn.Intention.From
		from = msgIn.Intention.To
	case circulation.ValueKindResponse:
		id = msgIn.Response.IntentionID
		to = msgIn.Response.From
		from = msgIn.Response.To
	default:
		// Best-effort fallback
	}

	return circulation.Message{
		Kind: circulation.ValueKindResponse,
		Response: circulation.Response{
			IntentionID: id,
			To:          to,
			From:        from,
			Status:      circulation.ValueStatusError,
			Error: &circulation.ResponseProblem{
				Origin:  circulation.ValueOriginMatter,
				Code:    code,
				Message: message,
				Details: details,
			},
		},
	}
}
