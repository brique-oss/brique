/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package comm

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// read.state describes the egress queue of an interface with the default size of the code.
func TestReadStateStatesTheEgressDefaultOfTheCode(t *testing.T) {
	raw, err := os.ReadFile("../reflexive/capacity/read.state.json")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`egress_buffer, default (\d+)`).FindSubmatch(raw)
	if match == nil {
		t.Fatal("read.state no longer states the default of egress_buffer")
	}
	if places, _ := strconv.Atoi(string(match[1])); places != defaultEgressBuffer {
		t.Fatalf("read.state states %d places, the code uses %d", places, defaultEgressBuffer)
	}
}
