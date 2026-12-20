/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
)

// Entries that only the tests use (review X7-16). They are thin forms of the production entries,
// kept out of the engine binary; the tests of the external package see them too.

func (l *ExecutionLoop) invokeAndAwait(in circulation.Intention) (circulation.Response, error) {
	return l.invokeAndAwaitWithTimeout(in, 0)
}

func (l *ExecutionLoop) invokeAndAwaitWithTimeout(in circulation.Intention, timeout time.Duration) (circulation.Response, error) {
	return l.invokeAndAwaitUnder(in, timeout, nil)
}

func (l *ExecutionLoop) invokeNoWait(in circulation.Intention) error {
	return l.invokeNoWaitUnder(in, nil)
}

// NewExecutionLoop is the test form of newExecutionLoop.
func NewExecutionLoop(frame *junction.ContextRegistry, engineCfg map[string]any) *ExecutionLoop {
	return newExecutionLoop(frame, ParseExecutionCfg(engineCfg))
}

// dispatchIntention is the test form of dispatchIntentionAuthorized.
func (l *ExecutionLoop) dispatchIntention(msg circulation.Message) {
	l.dispatchIntentionAuthorized(msg)
}

// registerPending is the test form of registerPendingEntry.
func (l *ExecutionLoop) registerPending(intentionID string) (ch chan circulation.Message, ok bool) {
	return l.registerPendingEntry(intentionID, newPendingEntry())
}

// dispatchResponse is the test form of routeResponse.
func (l *ExecutionLoop) dispatchResponse(msg circulation.Message) {
	if fwd, ok := l.routeResponse(msg); ok {
		l.emitToComm(fwd)
	}
}

// runDSLOrchestrator is the test form of runDSLOrchestratorUnder.
func (l *ExecutionLoop) runDSLOrchestrator(msg circulation.Message) {
	l.runDSLOrchestratorAuthorized(msg)
}

func (l *ExecutionLoop) runDSLOrchestratorAuthorized(msg circulation.Message) {
	l.runDSLOrchestratorUnder(msg, nil)
}
