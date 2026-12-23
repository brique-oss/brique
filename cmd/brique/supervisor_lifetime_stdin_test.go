/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"os"
	"testing"
	"time"
)

// A host that can only pass its stdio (Node on Windows) gives the lifetime as the engine's standard input.
func TestSupervisorLifetimeCanBeTheStandardInput(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := supervisorLifetimeStdin
	supervisorLifetimeStdin = reader
	defer func() { supervisorLifetimeStdin = previous }()
	lost, cleanup, err := startSupervisorLifetime("stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if supervisorLifetimeAlreadyLost(lost) {
		t.Fatal("lifetime lost while the host holds the input")
	}
	_ = writer.Close()
	select {
	case <-lost:
	case <-time.After(time.Second):
		t.Fatal("the end of the standard input was not seen as the end of the lifetime")
	}
}
