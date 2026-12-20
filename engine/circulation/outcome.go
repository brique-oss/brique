/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package circulation

// The outcome of an intention answered with an error (review X3-01). The responder that knows it says it in
// error.details.outcome; readers (the DSL, the wrapper libraries, the agentic cores) decide from it, never from a
// list of reasons:
//
//   - not_run: nothing of the intention was done (no room, the destination was stopped before anything left); it is
//     safe to send it again.
//   - unknown: it may have run (the connection dropped after it was written, the answer did not come in time); it
//     must not be sent again blindly.
//
// Without it, the response says nothing about the effect: a refusal by the capacity itself, after its own checks.
const (
	ValueOutcomeNotRun  = "not_run"
	ValueOutcomeUnknown = "unknown"
)

// ReasonDetails is the error.details of a refusal with its reason and, when the responder knows it, its outcome.
func ReasonDetails(reason, outcome string) map[string]any {
	details := map[string]any{KeyReason: reason}
	if outcome != "" {
		details[KeyOutcome] = outcome
	}
	return details
}

// BusyDetails is the error.details of a refusal for lack of room (code unavailable).
func BusyDetails() map[string]any { return ReasonDetails(ValueReasonBusy, ValueOutcomeNotRun) }

// OutcomeOf reads error.details.outcome of a response; empty when the responder did not say.
func OutcomeOf(response Response) string {
	if response.Error == nil {
		return ""
	}
	outcome, _ := response.Error.Details[KeyOutcome].(string)
	return outcome
}
