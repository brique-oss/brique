/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"testing"
	"time"
)

// A wrapper is killed after its stop_timeout_ms, never later than 3 s and also when it declares none: the engine
// stops within its own budget.
//
//brique:covers wrapper.stop | Stop is best effort
//brique:covers wrapper.restart | Stop is performed first, as wrapper.stop
func TestWrapperStopGraceIsBoundedByTheEngineBudget(t *testing.T) {
	for declared, want := range map[int]time.Duration{0: 3 * time.Second, -1: 3 * time.Second, 1000: time.Second, 45000: 3 * time.Second} {
		if got := (WrapperRuntimeCfg{StopTimeoutMs: declared}).stopGrace(); got != want {
			t.Fatalf("stop_timeout_ms %d gives a grace of %v, want %v", declared, got, want)
		}
	}
}
