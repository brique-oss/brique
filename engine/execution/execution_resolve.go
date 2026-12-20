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
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

// runUserJobAuthorized
//
// Functional role (Brique DSL):
// - >sequence:
//   - stop early on loop shutdown
//   - require frame and intention message kind
//   - validate intention id and authorization
//   - resolve capability into DSL or wrapper-backed style
//   - ensure wrapper readiness for compiled/interpreted capacities
//   - branch on style:
//     - `dsl` -> delegate to the local DSL orchestrator
//     - `compiled|interpreted` -> rewrite to wrapper transport and emit through Comm as fire-and-forget
//
//
// Expected Message Fields:
// - message fields consumed directly or indirectly:
//   - `intention`
//   - `intention.intentionid`
//   - `intention.to`
//   - `intention.to.cap`
//   - `intention.to.context`
//   - `intention.correlation.parent_intention_id`
//   - `intention.correlation.root_intention_id`
//   - `kind`
//
// Expected Params Keys/values:
// - params keys consumed indirectly via delegated handlers:
//   - `circulation.KeyErrorText`
//   - `circulation.KeyMessage`
//
// Produced Response Fields:
// - Valid:
//   - response fields may be emitted indirectly by `runDSLOrchestrator` or downstream wrappers.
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
//   - `circulation.KeyReason`
//
// Produced Trace:
// - Valid:
//   - delegated helpers may emit wrapper lifecycle traces, await traces, pending traces, or family-error traces.
// - On error:
//   - emits family-error traces for validation, resolution, readiness, or timeout failures.
//
// Produced Outbound Message:
// - Valid:
//   - may emit DSL-orchestrated traffic through downstream helpers.
//   - may emit one wrapper-bound intention through Comm for compiled/interpreted capacities.
// - On error:
//   - emits one error response to Comm plus the associated trace traffic on the first failing branch.
//
// State/Storage Effects:
// - may rewrite and forward one intention to Comm.
// - may trigger wrapper start/build workflows indirectly through readiness checks.
//
// Inputs:
// - msg: intention message of type user
//
//
// Outputs:
// - no direct return value; observable outputs are side effects of delegated handlers only.
//
//
// Contract:
// - User job exits on first validation, resolution, readiness, or dispatch failure.
// - Silent no-op when the loop is already stopping/stopped, when `frame` is nil, or when `msg.Kind` is not intention.
// - `await_response` is not enforced generically at this level.
// - For `compiled|interpreted`, Execution only rewrites to wrapper transport and emits through Comm; response correlation belongs to downstream routing, not to this emitting Execution loop.
// - Request/response waiting is reserved for explicit local orchestration paths (for example DSL-specific bridges), not for wrapper-backed fire-and-forget dispatch.

func (l *ExecutionLoop) runUserJobAuthorized(msg circulation.Message, source ...junction.Delivery) {
	select {
	case <-l.done:
		return
	default:
	}

	if l.frame == nil || msg.Kind != circulation.ValueKindIntention {
		return
	}
	in := msg.Intention
	externalRoot := len(source) == 1
	var externalRequest junction.Delivery
	var dslParent *junction.Delivery
	// actingRequest carries the authority of the capacity's own sub-calls; it is
	// externalRequest unless the capacity runs as_owner.
	var actingRequest junction.Delivery
	if externalRoot {
		if _, external := source[0].ExternalAdmission(); !external {
			externalRoot = false
		} else {
			externalRequest = source[0]
		}
	}
	if externalRoot {
		cleanup, err := l.bindExternalRequest(source[0])
		if err != nil {
			l.emitExternalExecutionError(source[0], circulation.ValueCodeUnavailable, err.Error())
			return
		}
		defer cleanup()
		// The private dispatch was resolved in the capacity's Context. This
		// loop owns the implementation and only enforces its readiness.
		if wrapper, marked := externalRequest.ExternalWrapperDispatch(); marked {
			if l.ensureWrapperReady(wrapper, in) {
				return
			}
			l.emitToComm(msg, externalRequest)
			return
		}
		// D13: the implementation runs with the caller's rights. A DSL capacity
		// derives its steps under the caller's admission; a wrapper does so through
		// its delegation handle. The other paths below do not use the source.
		acting, err := l.deriveActing(externalRequest)
		if err != nil {
			l.emitExternalExecutionError(externalRequest, circulation.ValueCodeUnauthorized, "capability denied")
			return
		}
		actingRequest = acting
		dslParent = &acting
		source = nil
	}

	if in.IntentionID == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid, map[string]any{circulation.KeyReason: circulation.ValueReasonMissingIntentionID}, "intention_id is required"))
		return
	}

	// 1) Authorization is decided at admission (Comm ingress, engine/SECURITY.md); the loop does
	// not decide it again (review X7-14).

	// 1b) Wrapper-transport relay (cross-context capacity call, forwarded here
	// by Comm ingress because this context owns the wrapper the capacity's
	// entry.Wrapper points to). The capacity itself may be declared in a
	// different context than the one owning its wrapper: resolveIn/getCapEntry
	// only know about capacities declared locally, so they must not be
	// consulted here — the caller's own resolveIn already resolved the
	// capacity and rewrote to.context to this wrapper transport address. Only
	// readiness of the wrapper this context owns is this context's concern;
	// once ready, the original message is relayed to Comm unchanged.
	if wrapperName := shared.WrapperNameFrom(string(in.To.Context)); wrapperName != "" {
		if prepared := preparedInventory(l.frame); prepared != nil &&
			!prepared.AllowsTransportBinding(wrapperName, string(l.frame.CtxId), string(in.To.Context), in.To.Cap) {
			l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration,
				map[string]any{circulation.KeyReason: circulation.ValueReasonWrapperNotConfigured},
				"relayed capacity binding is not in the prepared wrapper inventory"))
			return
		}
		if abort := l.ensureWrapperReady(wrapperName, in); abort {
			return
		}
		l.emitToComm(msg, source...)
		return
	}

	// 2) Resolution
	style, entry, rerr := l.resolveIn(in)
	if rerr {
		return
	}
	// 3) Runtime readiness enforcement (wrappers only)
	// Readiness is enforced only for wrappers owned by this context. A wrapper
	// reachable solely through a remote boundary is not built/started here:
	// build/run/ready remains the exclusive responsibility of its owning
	// context, enforced there when the rewritten intention reaches it.
	if style == configuration.ValueConfigStyleCompiled || style == configuration.ValueConfigStyleInterpreted {
		if l.wrapperIsLocal(entry.Wrapper) {
			if abort := l.ensureWrapperReady(entry.Wrapper, in); abort {
				return
			}
		}
	}

	// 4) Dispatch / Execute
	switch style {
	case configuration.ValueConfigStyleDSL:
		l.runDSLOrchestratorUnder(msg, dslParent)
		return

	case configuration.ValueConfigStyleCompiled, configuration.ValueConfigStyleInterpreted:
		if externalRoot {
			delegated, err := junction.DispatchExternalToWrapper(actingRequest, entry.Wrapper)
			if err != nil {
				l.emitExternalExecutionError(externalRequest, circulation.ValueCodeUnavailable, err.Error())
				return
			}
			l.emitToComm(msg, delegated)
			return
		}
		// For compiled/interpreted capacities, Execution emits privileged wrapper transport:
		// - resolve wrapper name from the capacity registry entry (entry.Wrapper)
		// - compute relative path from original internal to.context using wrapper boundary ctx_id
		// - rewrite msg.Intention.To.Context to "@wrapper_<name>:/<rel>"
		// - send to Comm (Comm will route to the boundary and then to wrapper on ingress)
		l.rewriteToWrapperTransport(&msg, entry.Wrapper)

		// Dispatch is performed exclusively via Comm with the rewritten message.
		l.emitToComm(msg, source...)
		return

	default:
		return
	}
}

// resolveIn
//
// Functional role (Brique DSL):
// - resolve user intention capability into dispatch style and registry entry, or emit resolution error.
//
//
// Expected Message Fields:
// - intention fields consumed directly or indirectly via `errorResp`:
//   - `intention`
//   - `intention.intentionid`
//   - `intention.to`
//   - `intention.to.cap`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none directly from this function.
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
//   - none.
// - On error:
//   - `circulation.KeyReason`
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
// - On error:
//   - emits family-error traces for missing/unknown capabilities or wrapper configuration failures.
//
// Produced Outbound Message:
// - Valid:
//   - none directly from this function.
// - On error:
//   - emits one resolution error response to Comm plus the associated trace traffic.
//
// State/Storage Effects:
// - reads the in-memory capability cache and may load capability descriptors from disk indirectly.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - in: user intention
//
//
// Outputs:
// - returns (string, CapEntry, bool).
//
//
// Contract:
// - On error, helper emits response and returns `(_,_,true)`.
// - Unknown `entry.Kind` fails closed without emitting an additional response in this helper.

func (l *ExecutionLoop) resolveIn(in circulation.Intention) (string, CapEntry, bool) {
	cap := strings.TrimSpace(in.To.Cap)
	if cap == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid, map[string]any{circulation.KeyReason: circulation.ValueReasonMissingCapName}, "capacity name is required"))
		return "", CapEntry{}, true
	}

	entry, ok := l.getCapEntry(cap)
	if !ok {
		l.emitResponseError(errorResp(in, circulation.ValueCodeNotFound, map[string]any{circulation.KeyReason: circulation.ValueReasonUnknownCap}, "capacity is unknown"))
		return "", CapEntry{}, true
	}

	if prepared := preparedInventory(l.frame); prepared != nil &&
		(entry.Kind == "compiled" || entry.Kind == "interpreted") &&
		!prepared.AllowsBinding(entry.Wrapper, entry.Kind, string(l.frame.CtxId), cap) {
		l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration,
			map[string]any{circulation.KeyReason: circulation.ValueReasonWrapperNotConfigured},
			"capacity binding is not in the prepared wrapper inventory"))
		return "", CapEntry{}, true
	}

	switch entry.Kind {
	case "dsl":
		return configuration.ValueConfigStyleDSL, entry, false
	case "compiled":
		if entry.Wrapper == "" {
			l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration, map[string]any{circulation.KeyReason: circulation.ValueReasonWrapperNotConfigured}, "no wrapper name configured for the pointed capacity"))
			return "", CapEntry{}, true
		}
		if !l.wrapperReachable(entry.Wrapper) {
			l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration, map[string]any{circulation.KeyReason: circulation.ValueReasonWrapperNotConfigured}, "no wrapper configured for the pointed capacity"))
			return "", CapEntry{}, true
		}
		return configuration.ValueConfigStyleCompiled, entry, false
	case "interpreted":
		if entry.Wrapper == "" {
			l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration, map[string]any{circulation.KeyReason: circulation.ValueReasonWrapperNotConfigured}, "no wrapper name configured for the pointed capacity"))
			return "", CapEntry{}, true
		}
		if !l.wrapperReachable(entry.Wrapper) {
			l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration, map[string]any{circulation.KeyReason: circulation.ValueReasonWrapperNotConfigured}, "no wrapper configured for the pointed capacity"))
			return "", CapEntry{}, true
		}
		return configuration.ValueConfigStyleInterpreted, entry, false
	default:
		// Fail-closed with feedback: an unsupported kind is a descriptor
		// configuration error, never a silent drop.
		l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration, map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidConfiguration}, "capacity has an unsupported kind"))
		return "", CapEntry{}, true
	}
}

// wrapperReachable reports whether wrapperName is either configured locally
// in this context's execution config, or bound to another context's wrapper
// boundary in the instance-wide comm registry.
//
// A capacity's `kind` (compiled|interpreted) and its `wrapper` name are
// declared where the capacity itself lives; the wrapper process backing that
// name may be owned by a different context. Local absence is therefore not
// conclusive on its own — the comm registry (`wrapper_boundary`, populated by
// every context at startup) is the instance-wide source of truth for where a
// wrapper name actually lives.
func (l *ExecutionLoop) wrapperReachable(wrapperName string) bool {
	if _, ok := l.getWrapperCfg(wrapperName); ok {
		return true
	}
	if l.frame == nil || l.frame.CtxCommReg == nil {
		return false
	}
	boundaryID, ok := l.frame.CtxCommReg.ResolveWrapperBoundary(wrapperName)
	return ok && strings.TrimSpace(string(boundaryID)) != ""
}

// wrapperIsLocal reports whether wrapperName is configured in this context's
// own execution config (as opposed to reachable only through a remote
// wrapper boundary).
func (l *ExecutionLoop) wrapperIsLocal(wrapperName string) bool {
	_, ok := l.getWrapperCfg(wrapperName)
	return ok
}

// resolveResp
//
// Functional role (Brique DSL):
// - resolve response caller capability style from response routing metadata, or trace response-path resolution error.
//
//
// Expected Message Fields:
// - Fields read directly or via called sub-functions in this file:
//   - `response.intentionid`
//   - `response.to`
//   - `response.to.cap`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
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
//   - emits response-path error traces for unresolved response destinations or wrapper configuration mismatches.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - emits trace messages for response-path resolution failures.
//
// State/Storage Effects:
// - reads the capability cache and execution wrapper config.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - resp: response envelope
//
//
// Outputs:
// - returns (string, CapEntry, bool).
//
//
// Contract:
// - Response-path resolver; does not emit response messages.
// - All failure paths trace the resolution error and return `(_,_,false)`.

func (l *ExecutionLoop) resolveResp(resp circulation.Response) (string, CapEntry, bool) {
	cap := strings.TrimSpace(resp.To.Cap)
	if cap == "" {
		// minimal, consistent tracing; don't emit an error response here (we're already in a response path)
		l.traceResponseError(resp.IntentionID, circulation.ValueReasonMissingCapName, "response.To.cap is required")
		return "", CapEntry{}, false
	}

	entry, ok := l.getCapEntry(cap)
	if !ok {
		l.traceResponseError(resp.IntentionID, circulation.ValueReasonUnknownCap, "unknown response.To.cap: "+cap)
		return "", CapEntry{}, false
	}

	switch entry.Kind {
	case "dsl":
		return configuration.ValueConfigStyleDSL, entry, true

	case "compiled":
		w := strings.TrimSpace(entry.Wrapper)
		if w == "" {
			l.traceResponseError(resp.IntentionID, circulation.ValueReasonWrapperNotConfigured, "cap has kind=compiled but no wrapper configured")
			return "", CapEntry{}, false
		}
		if !l.wrapperReachable(w) {
			l.traceResponseError(resp.IntentionID, circulation.ValueReasonWrapperNotConfigured, "wrapper not configured in execution config: "+w)
			return "", CapEntry{}, false
		}
		return configuration.ValueConfigStyleCompiled, entry, true

	case "interpreted":
		w := strings.TrimSpace(entry.Wrapper)
		if w == "" {
			l.traceResponseError(resp.IntentionID, circulation.ValueReasonWrapperNotConfigured, "cap has kind=interpreted but no wrapper configured")
			return "", CapEntry{}, false
		}
		if !l.wrapperReachable(w) {
			l.traceResponseError(resp.IntentionID, circulation.ValueReasonWrapperNotConfigured, "wrapper not configured in execution config: "+w)
			return "", CapEntry{}, false
		}
		return configuration.ValueConfigStyleInterpreted, entry, true

	default:
		l.traceResponseError(resp.IntentionID, circulation.ValueReasonUnknownCap, "cap has unknown kind: "+strings.TrimSpace(entry.Kind))
		return "", CapEntry{}, false
	}
}

// timeoutFor
//
// Functional role (Brique DSL):
// - compute await timeout for a user intention response.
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
// - none.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - in: intention
//
//
// Outputs:
// - returns `time.Duration`.
//
//
// Contract:
// - The silence budget of a DSL step: default_invoke_timeout_ms, or defaultStepSilence (10 s, three heartbeats missed).
//   Each `running` of the callee renews it (wrapper/Wrapper.md §9.1).

// defaultStepSilence is how long a DSL step waits for an answer or a `running` of its callee.
const defaultStepSilence = 10 * time.Second

func (l *ExecutionLoop) timeoutFor(in circulation.Intention) time.Duration {
	_ = in
	if l.cfg.DefaultInvokeTimeoutMs > 0 {
		return time.Duration(l.cfg.DefaultInvokeTimeoutMs) * time.Millisecond
	}
	return defaultStepSilence
}

// awaitResponseChan
//
// Functional role (Brique DSL):
// - await one response on pending channel with timeout and loop cancellation.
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
// - waits on the pending channel, timeout timer, and loop shutdown channel.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - ch: pending response channel
// - timeout: max wait duration
//
//
// Outputs:
// - returns (circulation.Message, bool).
//
//
// Contract:
// - Returns `false` on timeout, loop stop, or closed channel.

func (l *ExecutionLoop) awaitResponseChan(ch chan circulation.Message, timeout time.Duration) (circulation.Message, bool) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	for {
		select {
		case <-l.done:
			return circulation.Message{}, false
		case <-timer.C:
			return circulation.Message{}, false
		case msg, ok := <-ch:
			if !ok {
				return circulation.Message{}, false
			}
			// An intermediate "running" response signals a long-running
			// capacity is still in progress: keep waiting on the same
			// channel for the eventual final response, and reset the
			// timeout budget so a wrapper that keeps checking in can run
			// arbitrarily long — only silence beyond timeout is fatal.
			if msg.Kind == circulation.ValueKindResponse && msg.Response.Status == circulation.ValueStatusRunning {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(timeout)
				continue
			}
			return msg, true
		}
	}
}
