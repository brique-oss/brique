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
	"fmt"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

// emitToComm
//
// Functional role (Brique DSL):
// - emit message from execution family to communication family channel.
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
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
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
// - may block until the Comm family channel accepts the message or `l.done` closes.
// - may send one message on the Comm family channel.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - msg: message to emit
//
//
// Outputs:
// - no direct return value; observable outputs are side effects defined in this function.
//
//
// Contract:
// - Non-blocking with loop-stop cancellation path.
// - Silent no-op when `frame`, `frame.FamIn`, or the Comm family channel is absent.

func (l *ExecutionLoop) emitToComm(msg circulation.Message, source ...junction.Delivery) {
	if msg.Kind == circulation.ValueKindIntention {
		if _, bound := l.externalRequest(msg.Intention.IntentionID); bound {
			delegated := false
			if len(source) == 1 {
				_, delegated = source[0].ExternalWrapperDispatch()
			}
			if !delegated {
				parentID, rootID := executionCorrelationIDs(msg.Intention)
				l.sendToTrace(circulation.ValueKindIntention, msg.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilyError)
				return
			}
		}
	}
	if msg.Kind == circulation.ValueKindResponse {
		if request, bound := l.externalRequest(msg.Response.IntentionID); bound {
			canonicalizeExternalExecutionResponse(&msg.Response)
			if !externalExecutionResponseMatches(request, msg) {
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
	var delivery junction.Delivery
	if len(source) == 0 {
		delivery = l.frame.MustDelivery(msg)
	} else if len(source) == 1 {
		var err error
		delivery, err = junction.Forward(source[0], msg)
		if err != nil {
			return
		}
	} else {
		return
	}
	l.emitDeliveryToComm(delivery)
}

func (l *ExecutionLoop) emitDeliveryToComm(delivery junction.Delivery) bool {
	if l.frame == nil || l.frame.FamIn == nil {
		return false
	}
	commCh := l.frame.FamIn[shared.FamilyComm]
	if commCh == nil {
		return false
	}
	// Room first: an answer produced while the loop stops (context_stopped) is
	// delivered when Comm can take it. A select with a closed done would pick
	// at random between both ready cases and lose it.
	select {
	case commCh <- delivery:
		return true
	default:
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
// - emit execution trace event describing response-path error.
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
//   - emits one execution family-error trace for a response-path error.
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
// - emits one trace event through junction tracing.
//
// Inputs:
// - intentionId: correlated intention id
// - reason: reason code
// - userText: detail message
//
//
// Outputs:
// - no direct return value; observable outputs are side effects defined in this function.
//
//
// Contract:
// - Trace helper for response resolver/dispatch errors.

func (l *ExecutionLoop) traceResponseError(intentionId string, reason string, userText string) {
	l.emitTrace(circulation.TraceWire{
		TraceKind:   circulation.ValueTraceFamilyError,
		Family:      circulation.ValueOriginExecution,
		IntentionId: intentionId,
		ReasonCode:  reason,
		UserText:    userText,
	})
}

// emitTrace emits tw through junction.TraceEmit, which gates first and stamps
// the timestamp only for admitted traces.
func (l *ExecutionLoop) emitTrace(tw circulation.TraceWire) {
	if l.frame == nil {
		return
	}
	junction.TraceEmit(l.frame, tw)
}

// sendToTrace
//
// Functional role (Brique DSL):
// - emit execution family trace event with correlation metadata.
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
//   - emits one execution trace marker for the requested lifecycle/event point.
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
// - emits one trace event through junction tracing.
//
// Inputs:
// - msgKind, intentionId, parentIntentionId, rootIntentionId, traceKind
//
//
// Outputs:
// - no direct return value; observable outputs are side effects defined in this function.
//
//
// Contract:
// - Generic execution trace emission helper.

func (l *ExecutionLoop) sendToTrace(msgKind string, intentionId string, parentIntentionId string, rootIntentionId string, traceKind string) {
	l.emitTrace(circulation.TraceWire{
		TraceKind:         traceKind,
		Family:            circulation.ValueOriginExecution,
		IntentionId:       intentionId,
		ParentIntentionId: parentIntentionId,
		RootIntentionId:   rootIntentionId,

		MsgKind:    msgKind,
		ReasonCode: "",
		UserText:   "",
	})
}

// emitResponseError
//
// Functional role (Brique DSL):
// - trace error response details and forward error response to Comm.
//
//
// Expected Message Fields:
// - response fields consumed directly or indirectly:
//   - `kind`
//   - `response`
//   - `response.error`
//   - `response.error.code`
//   - `response.error.details`
//   - `response.intentionid`
//   - `response.from`
//   - `response.to`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - response.intentionid via forwarded `msg`.
//   - response.to via forwarded `msg`.
//   - response.from via forwarded `msg`.
//   - response.status via forwarded `msg`.
//   - response.error.origin via forwarded `msg`.
//   - response.error.code via forwarded `msg`.
//   - response.error.message via forwarded `msg`.
//   - response.error.details via forwarded `msg`.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - response error detail keys forwarded unchanged from `msg.Response.Error.Details`.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - emits one execution family-error trace describing the forwarded error response.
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
// - msg: response envelope expected to be error response
//
//
// Outputs:
// - no direct return value; observable outputs are side effects defined in this function.
//
//
// Contract:
// - Non-response messages are ignored.
// - Assumes `msg.Response.Error` is non-nil; callers are responsible for providing a well-formed error response.

func (l *ExecutionLoop) emitResponseError(msg circulation.Message) {
	if msg.Kind != circulation.ValueKindResponse {
		return
	}
	intentionId := msg.Response.IntentionID
	reason := msg.Response.Error.Code
	var parts []string
	for k, v := range msg.Response.Error.Details {
		parts = append(parts, fmt.Sprintf("%s=%v", k, v))
	}
	userText := strings.Join(parts, " | ")
	l.traceResponseError(intentionId, reason, userText)
	l.emitToComm(msg)
}

// errorResp
//
// Functional role (Brique DSL):
// - build standardized execution error response from an intention.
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
//   - error detail keys provided in `details`.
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
// - in: source intention
// - code, details, message: error payload
//
//
// Outputs:
// - returns `circulation.Message`.
//
//
// Contract:
// - Convenience wrapper around `errorFor`.

func errorResp(in circulation.Intention, code string, details map[string]any, message string) circulation.Message {
	return errorFor(circulation.Message{Kind: circulation.ValueKindIntention, Intention: in}, code, details, message)
}

// errorFor
//
// Functional role (Brique DSL):
// - build standardized execution error response from either an intention or a response envelope.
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
//   - error detail keys provided in `details`.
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
// - msgIn: source intention/response message
// - code, details, message: error payload
//
//
// Outputs:
// - returns `circulation.Message`.
//
//
// Contract:
// - Unknown input kinds produce a best-effort response with empty routing fields.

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
		// Best-effort fallback (shouldn't happen): no routing info.
	}

	return circulation.Message{
		Kind: circulation.ValueKindResponse,
		Response: circulation.Response{
			IntentionID: id,
			To:          to,
			From:        from,
			Status:      circulation.ValueStatusError,
			Error: &circulation.ResponseProblem{
				Origin:  circulation.ValueOriginExecution,
				Code:    code,
				Message: message,
				Details: details,
			},
		},
	}
}

// acquireJob reserves one user-job slot without blocking.
func (l *ExecutionLoop) acquireJob() bool {
	if l.jobSem == nil {
		return true
	}
	select {
	case l.jobSem <- struct{}{}:
		return true
	default:
		return false
	}
}

func (l *ExecutionLoop) releaseJob() {
	if l.jobSem == nil {
		return
	}
	select {
	case <-l.jobSem:
	default:
	}
}
