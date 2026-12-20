/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package matter

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// matter.read states the inline threshold a caller can count on; it is the constant of the code.
func TestMatterReadStatesTheInlineDefaultOfTheCode(t *testing.T) {
	raw, err := os.ReadFile("capacity/matter.read.json")
	if err != nil {
		t.Fatal(err)
	}
	match := regexp.MustCompile(`inline_max_bytes and defaults to (\d+) KiB`).FindSubmatch(raw)
	if match == nil {
		t.Fatal("matter.read no longer states the default of inline_max_bytes")
	}
	if kib, _ := strconv.Atoi(string(match[1])); int64(kib)<<10 != defaultInlineMaxBytes {
		t.Fatalf("matter.read states %s KiB, the code uses %d bytes", match[1], defaultInlineMaxBytes)
	}
}
