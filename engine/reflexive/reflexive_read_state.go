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

package reflexive

import (
	"fmt"
	"strings"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

// capReadState
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/read.state.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *ReflexiveLoop) capReadState(msg circulation.Message) {
	if msg.Kind != circulation.ValueKindIntention {
		return
	}
	in := msg.Intention

	// -----------------------------
	// 1) Parse include (optional)
	// -----------------------------
	// Default: all five sections.
	include := map[string]bool{
		circulation.KeyContext:    true,
		circulation.KeyTrace:      true,
		circulation.KeyWrappers:   true,
		circulation.KeyFamilies:   true,
		circulation.KeyInterfaces: true,
	}

	if in.Params != nil {
		if raw, ok := in.Params[circulation.KeyInclude].([]any); ok {
			for k := range include {
				include[k] = false
			}
			for _, it := range raw {
				s, ok := it.(string)
				if !ok {
					continue
				}
				s = strings.TrimSpace(strings.ToLower(s))
				if _, known := include[s]; known {
					include[s] = true
				}
			}
		}
	}

	payload := map[string]any{}

	// -----------------------------
	// 2) Context identity (frame)
	// -----------------------------
	if include[circulation.KeyContext] {
		payload[circulation.KeyContext] = map[string]any{
			circulation.KeyContextId: safeStr(func() string {
				if l.frame != nil {
					return l.frame.CtxId
				}
				return ""
			}()),
			configuration.KeyContextName: safeStr(func() string {
				if l.frame != nil {
					return l.frame.CtxName
				}
				return ""
			}()),
			configuration.KeyCxtExtName: safeStr(func() string {
				if l.frame != nil {
					return l.frame.CtxExtName
				}
				return ""
			}()),
			configuration.KeyCtxVersion: safeStr(func() string {
				if l.frame != nil {
					return l.frame.CtxVersion
				}
				return ""
			}()),
			configuration.KeyEngineVersion: safeStr(func() string {
				if l.frame != nil {
					return l.frame.EngineVers
				}
				return ""
			}()),
			circulation.KeyContextDir: safeStr(func() string {
				if l.frame != nil {
					return l.frame.ContextDir
				}
				return ""
			}()),
		}
	}

	// -----------------------------
	// 3) Trace (frame)
	// -----------------------------
	if include[circulation.KeyTrace] {
		enabled := false
		level := configuration.ValueConfigTraceLevelNormal
		payloads := false
		if l.frame != nil {
			enabled = l.frame.TraceEnabled
			payloads = l.frame.TracePayloads
			if strings.TrimSpace(l.frame.TraceLevel) != "" {
				level = l.frame.TraceLevel
			}
		}
		payload[circulation.KeyTrace] = map[string]any{
			configuration.KeyTraceEnabled:  enabled,
			configuration.KeyTraceLevel:    level,
			configuration.KeyTracePayloads: payloads,
		}
	}

	// -----------------------------
	// 4) Wrappers (frame.Wrappers)
	// -----------------------------
	if include[circulation.KeyWrappers] {
		payload[circulation.KeyWrappers] = snapshotWrappers(l.frame)
	}

	// -----------------------------
	// 5) Families (frame.Runtime)
	// -----------------------------
	if include[circulation.KeyFamilies] {
		if l.frame != nil && l.frame.Runtime != nil && l.frame.Runtime.ListFamilyState != nil {
			payload[circulation.KeyFamilies] = snapshotFamilyStates(l.frame.Runtime.ListFamilyState())
		} else {
			payload[circulation.KeyFamilies] = map[string]any{}
		}
	}

	// -----------------------------
	// 6) Interfaces (communication egress queues)
	// -----------------------------
	if include[circulation.KeyInterfaces] {
		payload[circulation.KeyInterfaces] = snapshotInterfaces(l.frame)
	}

	// An external caller gets the reduced state (model §9.3, Z06): no file path,
	// no process id, no error text that may carry a path.
	if l.externalReadScope(in) != nil {
		reduceStateForExternal(payload)
	}

	l.emitResponseOK(in, payload)
}

// snapshotInterfaces reports, for each interface of the communication family, the queue in front of its writer
// and what the routing loops met there (see junction.InterfaceEgress). Waits are in milliseconds.
func snapshotInterfaces(frame *junction.ContextRegistry) []map[string]any {
	out := []map[string]any{}
	if frame == nil || frame.Runtime == nil || frame.Runtime.ListInterfaceEgress == nil {
		return out
	}
	toMs := func(ns int64) float64 { return float64(ns/1000) / 1000 }
	for _, item := range frame.Runtime.ListInterfaceEgress() {
		out = append(out, map[string]any{
			circulation.KeyName: item.Name,
			"type":              item.Type,
			"status":            item.Status,
			"queue_places":      item.Places,
			"queue_length":      item.Queued,
			"offers":            item.Offers,
			"found_full":        item.Full,
			"given_up":          item.Timeouts,
			"waited_ms":         toMs(item.WaitedNs),
			"longest_wait_ms":   toMs(item.MaxWaitNs),
		})
	}
	return out
}

// reduceStateForExternal removes host details from a read.state payload.
func reduceStateForExternal(payload map[string]any) {
	// The queues of the interfaces describe the host, not what an external caller may know.
	delete(payload, circulation.KeyInterfaces)
	if ctx, ok := payload[circulation.KeyContext].(map[string]any); ok {
		delete(ctx, circulation.KeyContextDir)
	}
	if wrappers, ok := payload[circulation.KeyWrappers].([]map[string]any); ok {
		reduced := make([]map[string]any, 0, len(wrappers))
		for _, wrapper := range wrappers {
			reduced = append(reduced, map[string]any{
				circulation.KeyName:      wrapper[circulation.KeyName],
				circulation.KeyProcState: wrapper[circulation.KeyProcState],
				circulation.KeyReady:     wrapper[circulation.KeyReady],
			})
		}
		payload[circulation.KeyWrappers] = reduced
	}
}

// snapshotFamilyStates
//
// Functional role (Brique DSL):
// - >sequence:
//   - >if family map is nil: return empty snapshot
//   - collect and sort family names
//   - convert family states to string-keyed values
//   - return deterministic family snapshot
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
// - allocates the returned snapshot map.
//
// Inputs:
// - m map[shared.FamilyName]shared.FamilyState.
//
// Outputs:
// - returns map[string]any.
//
// Contract:
// - Returns exactly one `map[string]any`.
// - Emits no response, trace, or outbound message.
// - Output order is deterministic through sorted family names.

func snapshotFamilyStates(m map[shared.FamilyName]shared.FamilyState) map[string]any {
	out := map[string]any{}
	if m == nil {
		return out
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, string(k))
	}
	sortStrings(keys)
	for _, k := range keys {
		out[k] = fmt.Sprintf("%v", m[shared.FamilyName(k)])
	}
	return out
}

// snapshotWrappers
//
// Functional role (Brique DSL):
// - >sequence:
//   - >if frame or wrapper registry is nil: return empty slice
//   - collect non-empty wrapper names
//   - sort wrapper names deterministically
//   - read each wrapper state under lock
//   - append serializable wrapper snapshots
//   - return wrapper snapshot slice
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
// - allocates the returned wrapper snapshot slice and item maps.
//
// Inputs:
// - frame *junction.ContextRegistry.
//
// Outputs:
// - returns []map[string]any.
//
// Contract:
// - Returns exactly one `[]map[string]any`.
// - Emits no response, trace, or outbound message.
// - Wrapper state is read under wrapper lock and emitted in sorted wrapper-name order.

func snapshotWrappers(frame *junction.ContextRegistry) []map[string]any {
	if frame == nil || frame.Wrappers == nil {
		return []map[string]any{}
	}
	names := make([]string, 0, len(frame.Wrappers))
	for k := range frame.Wrappers {
		if strings.TrimSpace(k) != "" {
			names = append(names, k)
		}
	}
	sortStrings(names)

	out := make([]map[string]any, 0, len(names))
	for _, name := range names {
		st := frame.Wrappers[name]
		if st == nil {
			continue
		}

		st.Lock()
		item := map[string]any{
			circulation.KeyName:       name,
			circulation.KeyProcState:  fmt.Sprintf("%v", st.ProcState),
			circulation.KeyPID:        st.PID,
			circulation.KeyReady:      st.Ready,
			circulation.KeyBuilding:   st.GetBuilding(),
			circulation.KeyStarting:   st.GetStarting(),
			circulation.KeyBuildAt:    timeOrEmpty(st.BuiltAt),
			circulation.KeyStartedAt:  timeOrEmpty(st.StartedAt),
			circulation.KeyReadyAt:    timeOrEmpty(st.ReadyAt),
			circulation.KeyLastExitAt: timeOrEmpty(st.LastExitAt),
		}
		if !st.StopRequestedAt.IsZero() {
			item[circulation.KeyStopRequestedAt] = timeOrEmpty(st.StopRequestedAt)
		}
		if st.LastError != nil {
			item[circulation.KeyLastError] = st.LastError.Error()
		}
		if st.ReadyErr != nil {
			// Degraded: its last launch failed. A later call starts it again (after 5 s, or once a source changed for a
			// build failure), and wrapper.restart at once.
			item[circulation.KeyReadyError] = st.ReadyErr.Error()
			item[circulation.KeyDegraded] = true
			item[circulation.KeyReadyFailedAt] = timeOrEmpty(st.ReadyFailedAt)
		}
		st.Unlock()

		out = append(out, item)
	}
	return out
}

// timeOrEmpty
//
// Functional role (Brique DSL):
// - >sequence:
//   - >if time is zero: return empty string
//   - convert time to UTC
//   - render time as RFC3339Nano string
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
// - t time.Time.
//
// Outputs:
// - returns string.
//
// Contract:
// - Returns exactly one string.
// - Emits no response, trace, or outbound message.
// - Zero time maps to the empty string.

func timeOrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// safeStr
//
// Functional role (Brique DSL):
// - >sequence:
//   - trim surrounding whitespace from the input string
//   - return the normalized string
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
// - s string.
//
// Outputs:
// - returns string.
//
// Contract:
// - Returns exactly one string.
// - Emits no response, trace, or outbound message.

func safeStr(s string) string { return strings.TrimSpace(s) }

// sortStrings
//
// Functional role (Brique DSL):
// - >sequence:
//   - iterate over the string slice
//   - shift out-of-order items backward
//   - leave the input slice sorted in ascending order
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
// - mutates the input slice in place.
//
// Inputs:
// - a []string.
//
// Outputs:
// - no direct return value; mutates input slice in place.
//
// Contract:
// - Emits no response, trace, or outbound message.
// - Uses in-place insertion sort.

func sortStrings(a []string) {
	for i := 1; i < len(a); i++ {
		j := i
		for j > 0 && a[j] < a[j-1] {
			a[j], a[j-1] = a[j-1], a[j]
			j--
		}
	}
}

// capReadCapacity
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/read.capacity.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *ReflexiveLoop) capReadCapacity(msg circulation.Message) {
	in := msg.Intention
	if in.Params == nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonMissingParams},
			"params.cap_name is required"))
		return
	}
	capName, _ := in.Params["cap_name"].(string)
	capName = strings.TrimSpace(capName)
	if capName == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonMissingParams},
			"params.cap_name is required"))
		return
	}

	b, err := l.loadEngineCapacityJSON(capName)
	if err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeNotFound,
			map[string]any{circulation.KeyReason: "capacity_not_found", "cap_name": capName},
			err.Error()))
		return
	}

	obj, err := parseCapacityJSON(b)
	if err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration,
			map[string]any{circulation.KeyReason: "capacity_parse_failed"},
			err.Error()))
		return
	}

	includeRaw, _ := in.Params[circulation.KeyIncludeRaw].(bool)

	detail, _ := in.Params[circulation.KeyDetailParam].(string)
	if strings.TrimSpace(strings.ToLower(detail)) != circulation.ValueFull {
		obj = invokeDetailCapacityObject(obj)
	}

	payload := map[string]any{
		"cap_name":   capName,
		"descriptor": obj,
	}
	if includeRaw {
		payload["descriptor_json"] = string(b)
	}

	l.emitResponseOK(in, payload)
}

// invokeDetailCapacityObject
//
// Functional role (Brique DSL):
// - reduce a parsed capacity descriptor's functional.#root to {role, inputs, outputs, invocation_notes}, dropping narrative fields (effects, transformation_contract) not needed to build an invocation.
//
// Contract:
// - Only functional.#root is filtered; other top-level sections (brique, objective, subjective) and any sub-sections under #root are left untouched.
// - No-op when functional or functional.#root is absent or not an object.

func invokeDetailCapacityObject(obj map[string]any) map[string]any {
	functional, ok := obj[circulation.KeyFunctional].(map[string]any)
	if !ok {
		return obj
	}
	root, ok := functional[circulation.KeyDSLRoot].(map[string]any)
	if !ok {
		return obj
	}
	trimmedRoot := map[string]any{}
	for _, k := range []string{circulation.KeyRole, circulation.KeyInputs, circulation.KeyOutputs, circulation.KeyInvocationNotes} {
		if v, present := root[k]; present {
			trimmedRoot[k] = v
		}
	}
	trimmedFunctional := map[string]any{}
	for k, v := range functional {
		if k == circulation.KeyDSLRoot {
			continue
		}
		trimmedFunctional[k] = v
	}
	trimmedFunctional[circulation.KeyDSLRoot] = trimmedRoot

	trimmedObj := map[string]any{}
	for k, v := range obj {
		if k == circulation.KeyFunctional {
			continue
		}
		trimmedObj[k] = v
	}
	trimmedObj[circulation.KeyFunctional] = trimmedFunctional
	return trimmedObj
}
