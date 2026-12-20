package reflexive

import (
	"maps"
	"testing"

	"brique_engine/engine/circulation"
)

// Tests that inject a handler take a private copy before writing.
func (l *ReflexiveLoop) testCapTable() map[string]capHandler {
	l.caps = maps.Clone(l.caps)
	return l.caps
}

func TestDispatchOverrideIsLocal(t *testing.T) {
	first := &ReflexiveLoop{caps: canonicalCapTable}
	second := &ReflexiveLoop{caps: canonicalCapTable}
	first.testCapTable()["test.override"] = func(*ReflexiveLoop, circulation.Message) {}
	if first.caps["test.override"] == nil || second.caps["test.override"] != nil || canonicalCapTable["test.override"] != nil {
		t.Fatal("test override escaped the Loop")
	}
}
