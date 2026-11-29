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

package junction

import (
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/shared"
)

// TraceGateEnabled is the pre-filter. If it returns false, producers must not allocate more,
// must not serialize, and must not block.
//
// Policy source of truth is the ContextRegistry frame.
// TraceGateEnabled
//
// Functional role (Brique DSL):
// - evaluate trace gate from context trace policy and route event to minimal, normal, debug, or disabled admission branch.
//
// Expected Message Fields:
// - trace fields consumed directly or indirectly:
//   - `trace.trace_kind`
//   - `trace.reason_code`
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
//   - none directly from this function.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
// - frame *ContextRegistry, tw circulation.TraceWire.
//
// Outputs:
// - returns bool.
//
// Contract:
// - Disabled or nil frame fails closed; debug level admits all traces.
// - Empty trace level falls back to `configuration.ValueConfigTraceLevelNormal`.

func TraceGateEnabled(frame *ContextRegistry, tw circulation.TraceWire) bool {
	if frame == nil {
		return false
	}
	if !frame.TraceEnabled {
		return false
	}

	lvl := frame.TraceLevel
	if lvl == "" {
		lvl = configuration.ValueConfigTraceLevelNormal
	}

	switch lvl {
	case configuration.ValueConfigTraceLevelIntentions, configuration.ValueConfigTraceLevelMinimal:
		return traceAllowIntentions(tw)
	case configuration.ValueConfigTraceLevelExchanges:
		return traceAllowExchanges(tw)
	case configuration.ValueConfigTraceLevelDebug:
		return true
	case configuration.ValueConfigTraceLevelNormal:
		fallthrough
	default:
		return traceAllowNormal(tw)
	}
}

// traceAllowIntentions
//
// Functional role (Brique DSL):
// - admit intention messages at communication boundaries only.
//
// Expected Message Fields:
// - trace fields consumed directly:
//   - `trace.trace_kind`
//   - `trace.reason_code`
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
// - none.
//
// Inputs:
// - tw circulation.TraceWire.
//
// Outputs:
// - returns bool.
//
// Contract:
// - The legacy minimal level is an alias of intentions.

func traceAllowIntentions(tw circulation.TraceWire) bool {
	return (tw.TraceKind == circulation.ValueTraceCommIngress || tw.TraceKind == circulation.ValueTraceCommEgress) &&
		tw.MsgKind == circulation.ValueKindIntention
}

func traceAllowExchanges(tw circulation.TraceWire) bool {
	if tw.TraceKind != circulation.ValueTraceCommIngress && tw.TraceKind != circulation.ValueTraceCommEgress {
		return false
	}
	return tw.MsgKind == circulation.ValueKindIntention || tw.MsgKind == circulation.ValueKindResponse
}

func traceAllowOperational(tw circulation.TraceWire) bool {
	if traceAllowExchanges(tw) {
		return true
	}
	switch tw.TraceKind {
	case circulation.ValueTraceCommReject, circulation.ValueTraceCommDrop:
		return true

	case circulation.ValueTraceFamilyError, circulation.ValueTraceFamilySaturated:
		return true

	// pending / correlation essentials
	case circulation.ValueTracePendingResponse, circulation.ValueTracePendingOrphanId:
		return true

	// data-plane anomalies
	case circulation.ValueTraceLeaseFail:
		return true
	// optionally keep expiry, it’s often “buggy” symptom
	case circulation.ValueTraceLeaseExpired:
		return true

	default:
		return tw.ReasonCode != ""
	}
}

// traceAllowNormal
//
// Functional role (Brique DSL):
// - admit exchanges plus operational enter/exit, anomalies, await, and lease lifecycle events.
//
// Expected Message Fields:
// - trace fields consumed directly or indirectly via `traceAllowOperational`:
//   - `trace.trace_kind`
//   - `trace.reason_code`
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
// - none.
//
// Inputs:
// - tw circulation.TraceWire.
//
// Outputs:
// - returns bool.
//
// Contract:
// - Normal mode is a strict superset of minimal mode.

func traceAllowNormal(tw circulation.TraceWire) bool {
	if traceAllowOperational(tw) {
		return true
	}
	switch tw.TraceKind {
	case circulation.ValueTraceFamilyEnter,
		circulation.ValueTraceFamilyExit,
		circulation.ValueTraceCommEgress,
		circulation.ValueTraceCommDrop,
		circulation.ValueTraceAwaitIntention,

		// data-plane full story
		circulation.ValueTraceLeaseOpen,
		circulation.ValueTraceLeaseClose,
		circulation.ValueTraceLeaseUpload,
		circulation.ValueTraceLeaseDone,
		configuration.ValueConfigTraceLevelUser:
		return true
	default:
		return false
	}
}

// TraceEmit does: gate -> build Message(trace) -> non-blocking send
// TraceEmit
//
// Functional role (Brique DSL):
// - >sequence:
//   - stamp current context id into trace wire
//   - apply trace gate policy
//   - build trace message envelope
//   - try non-blocking send to Trace family inbox
//   - drop silently on closed route or backpressure
//
// Expected Message Fields:
// - trace fields consumed directly or indirectly:
//   - `trace.timestamp`
//   - `trace.trace_kind`
//   - `trace.reason_code`
//   - `trace.context_id`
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
//   - emits the admitted trace event after stamping it with the current context id.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - emits one trace message to the Trace family inbox when the gate admits the event and the route is writable.
// - On error:
//   - none.
//
// State/Storage Effects:
// - may enqueue one trace message on the Trace family inbox.
//
// Inputs:
// - frame *ContextRegistry, tw circulation.TraceWire.
//
// Outputs:
// - returns bool.
//
// Contract:
// - Requires a non-nil `frame`.
// - Producers never block on trace emission; rejected or undeliverable traces return `false`.
// - Missing Trace family channel or channel backpressure drops the trace silently and returns `false`.

func TraceEmit(frame *ContextRegistry, tw circulation.TraceWire) bool {
	tw.ContextID = frame.CtxId

	if !TraceGateEnabled(frame, tw) {
		return false
	}
	if !frame.TracePayloads {
		redactTracePayloads(&tw)
	}

	// Stamp lazily: a trace refused by the gate never pays for timestamp
	// formatting. Producers leave Timestamp empty; one that sets it keeps it.
	if tw.Timestamp == "" {
		tw.Timestamp = time.Now().UTC().Format(time.RFC3339Nano)
	}

	ch := frame.FamIn[shared.FamilyTrace]
	if ch == nil {
		return false
	}

	// Provenance is stamped by the engine from the admission of the chain's root,
	// never copied from a message: any value a producer left is replaced.
	tw.Principal, tw.Actor = "", ""
	if provider, ok := frame.CtxCommReg.(ProvenanceProvider); ok {
		root := tw.RootIntentionId
		if root == "" {
			root = tw.IntentionId
		}
		if principal, actor, found := provider.Provenance().Lookup(root); found {
			tw.Principal, tw.Actor = principal, actor
		}
	}

	msg := circulation.Message{
		Kind:  circulation.ValueKindTrace,
		TS:    tw.Timestamp,
		Trace: tw,
	}

	select {
	case ch <- frame.MustDelivery(msg):
		return true
	default:
		// drop: do not block producers
		return false
	}
}

// redactTracePayloads makes payloads=false a persistence guarantee, rather
// than merely a presentation rule applied later by trace.inspect.
func redactTracePayloads(tw *circulation.TraceWire) {
	if tw == nil {
		return
	}
	tw.Intention = nil
	tw.Response = nil
	tw.MessageTruncated = false
	tw.MessageBytes = 0
	tw.MessageSHA256 = ""
	tw.PayloadKeys = nil
	tw.UserText = ""
}
