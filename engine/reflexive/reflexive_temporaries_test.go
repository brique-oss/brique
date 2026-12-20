/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package reflexive

import (
	"os"
	"path/filepath"
	"testing"
)

// The temporary database of a trace.inspect an interrupted engine left is removed when the reflexive family starts;
// the trace segments stay (X1-06, E-07).
func TestStartRemovesTheTemporaryDatabaseOfAnInterruptedTraceInspect(t *testing.T) {
	l, _, ctxDir := newReflexiveLoopHarness(t)
	folder := filepath.Join(ctxDir, traceDirName)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	left := []string{".trace_projection_1.sqlite.tmp", ".trace_projection_1.sqlite.tmp-wal", ".trace_projection_1.sqlite.tmp-shm"}
	kept := []string{"trace-20261213T000000Z-000001.jsonl"}
	for _, name := range append(append([]string{}, left...), kept...) {
		if err := os.WriteFile(filepath.Join(folder, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l.Start()
	defer l.Stop()
	for _, name := range left {
		if _, err := os.Stat(filepath.Join(folder, name)); !os.IsNotExist(err) {
			t.Fatalf("%s is still there: %v", name, err)
		}
	}
	for _, name := range kept {
		if _, err := os.Stat(filepath.Join(folder, name)); err != nil {
			t.Fatalf("%s was removed: %v", name, err)
		}
	}
}
