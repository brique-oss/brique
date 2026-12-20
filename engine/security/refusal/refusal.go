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

// Package refusal defines what an EXTERNAL caller is told when it is refused, so
// that a resource it may not touch is indistinguishable from one that does not
// exist (SECURITY.md §4.4, D06). The precise rule that
// refused it belongs to the denial journal, never to the response.
package refusal

import (
	"brique_engine/engine/circulation"
)

// Reasons carried in the details of a canonical refusal.
const (
	ReasonNotFound         = "not_found"
	ReasonCapabilityDenied = "capability_denied"
)

// Canonical texts. They are part of the contract: a differential test compares
// the content of a refusal with the content of an absence.
const (
	MessageNotFound         = "not found"
	MessageCapabilityDenied = "not authorized"
)

// nonexistenceReasons are the details.reason values by which families say "no
// such element". They are the same fact as code not_found and are folded into it
// for an external caller.
var nonexistenceReasons = map[string]bool{
	circulation.ValueReasonUnknownMatter:      true,
	circulation.ValueReasonMatterNotInCatalog: true,
	circulation.ValueReasonUnknownStructure:   true,
	ReasonNotFound:                            true,
}

// NotFound is the problem for a resource that is absent or that the caller may
// not touch. origin is the family that answers.
func NotFound(origin string) *circulation.ResponseProblem {
	return &circulation.ResponseProblem{
		Origin: origin, Code: circulation.ValueCodeNotFound, Message: MessageNotFound,
		Details: map[string]any{circulation.KeyReason: ReasonNotFound},
	}
}

// CapabilityDenied is the problem for a capacity that is not granted or that does
// not exist.
func CapabilityDenied(origin string) *circulation.ResponseProblem {
	return &circulation.ResponseProblem{
		Origin: origin, Code: circulation.ValueCodeUnauthorized, Message: MessageCapabilityDenied,
		Details: map[string]any{circulation.KeyReason: ReasonCapabilityDenied},
	}
}

// IsNonexistence reports whether a problem says "that element is not there".
func IsNonexistence(problem *circulation.ResponseProblem) bool {
	if problem == nil {
		return false
	}
	if problem.Code == circulation.ValueCodeNotFound {
		return true
	}
	reason, _ := problem.Details[circulation.KeyReason].(string)
	return nonexistenceReasons[reason]
}

// IsNonexistenceReason is IsNonexistence for a bare reason string (item errors).
func IsNonexistenceReason(reason string) bool { return nonexistenceReasons[reason] }

// Canonicalize rewrites, in place, an error response for an external caller: "no such capacity" is the same refusal
// as "not granted" (D06, review X3-09), and any other absence is the canonical not-found; both keep only the origin.
// Any other failure keeps its code, message and details, except the engine's own error text (details.error): it
// is the text of a Go error and names files of the machine (review F8).
func Canonicalize(response *circulation.Response) {
	if response == nil || response.Error == nil {
		return
	}
	if reason, _ := response.Error.Details[circulation.KeyReason].(string); reason == circulation.ValueReasonUnknownCap {
		response.Error = CapabilityDenied(response.Error.Origin)
		return
	}
	if !IsNonexistence(response.Error) {
		response.Error = withoutErrorText(response.Error)
		return
	}
	response.Error = NotFound(response.Error.Origin)
}

// withoutErrorText returns the problem without details.error, copied so that the
// family's own details map is left as it was.
func withoutErrorText(problem *circulation.ResponseProblem) *circulation.ResponseProblem {
	if _, has := problem.Details[circulation.KeyErrorText]; !has {
		return problem
	}
	details := make(map[string]any, len(problem.Details)-1)
	for key, value := range problem.Details {
		if key != circulation.KeyErrorText {
			details[key] = value
		}
	}
	copied := *problem
	copied.Details = details
	return &copied
}

// ItemNotFound is the per-element error of a multi-element request, for an
// element that is absent or not readable. The element's own identifier is the
// caller's input and may be echoed.
func ItemNotFound() map[string]any {
	return map[string]any{circulation.KeyReason: ReasonNotFound, circulation.KeyMessage: MessageNotFound}
}

// ItemError is the per-element error of a multi-element answer for an element that
// is absent or that the caller may not touch: one shape for both.
func ItemError() map[string]any {
	return map[string]any{
		circulation.KeyCode:    circulation.ValueCodeNotFound,
		circulation.KeyMessage: MessageNotFound,
		circulation.KeyDetails: map[string]any{circulation.KeyReason: ReasonNotFound},
	}
}

// CanonicalizeItem rewrites the error of one answered element when it says
// "absent". It returns whether it did. The path of the element is dropped: it is
// derived from the filesystem and says more than the caller's own request did.
func CanonicalizeItem(item map[string]any) bool {
	problem, isMap := item[circulation.KeyError].(map[string]any)
	if !isMap {
		return false
	}
	code, _ := problem[circulation.KeyCode].(string)
	reason, _ := problem[circulation.KeyReason].(string)
	if details, ok := problem[circulation.KeyDetails].(map[string]any); ok {
		if r, ok := details[circulation.KeyReason].(string); ok {
			reason = r
		}
	}
	if code != circulation.ValueCodeNotFound && !nonexistenceReasons[reason] {
		return false
	}
	item[circulation.KeyError] = ItemError()
	delete(item, circulation.KeyPath)
	return true
}

// opaqueItemMessages are the texts an external caller reads for an element that
// failed on the engine's side: the family's own message is the text of a Go error
// and names files of the machine (review F3). Validation messages are kept: they
// are about the caller's own request.
var opaqueItemMessages = map[string]string{
	circulation.ValueCodeReadFail: "the element cannot be read",
	circulation.ValueCodeInternal: "internal failure",
}

// ScrubItem rewrites the error of one answered element that failed on the
// engine's side: its message becomes a fixed text and details.error is dropped.
// It returns whether it changed the element.
func ScrubItem(item map[string]any) bool {
	problem, isMap := item[circulation.KeyError].(map[string]any)
	if !isMap {
		return false
	}
	changed := false
	code, _ := problem[circulation.KeyCode].(string)
	if fixed, opaque := opaqueItemMessages[code]; opaque && problem[circulation.KeyMessage] != fixed {
		problem[circulation.KeyMessage] = fixed
		changed = true
	}
	if details, ok := problem[circulation.KeyDetails].(map[string]any); ok {
		if _, has := details[circulation.KeyErrorText]; has {
			delete(details, circulation.KeyErrorText)
			changed = true
		}
	}
	return changed
}
