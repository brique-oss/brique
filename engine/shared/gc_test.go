package shared

import (
	"runtime/debug"
	"testing"
)

// The engine raises the collector target only when the operator left GOGC
// unset; an explicit GOGC keeps the value the Go runtime read from it.
func TestTheEngineRaisesTheGCTargetUnlessGOGCIsSet(t *testing.T) {
	previous := debug.SetGCPercent(100)
	defer debug.SetGCPercent(previous)

	t.Setenv("GOGC", "")
	if got := ApplyEngineGC(); got != EngineGCPercent {
		t.Fatalf("ApplyEngineGC = %d, want %d", got, EngineGCPercent)
	}
	if got := debug.SetGCPercent(100); got != EngineGCPercent {
		t.Fatalf("collector target in force = %d, want %d", got, EngineGCPercent)
	}

	t.Setenv("GOGC", "150")
	debug.SetGCPercent(150) // what the runtime read from GOGC at startup
	if got := ApplyEngineGC(); got != 150 {
		t.Fatalf("ApplyEngineGC with GOGC=150 = %d, want 150", got)
	}
	if got := debug.SetGCPercent(100); got != 150 {
		t.Fatalf("an explicit GOGC was overridden: target in force = %d", got)
	}
}
