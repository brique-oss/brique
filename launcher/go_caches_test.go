/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"os/exec"
	"strings"
	"testing"
)

// keepGoCaches pins the Go module and build caches to those of the machine before a test moves HOME. Otherwise a
// `go build` run by the test puts a read-only module cache under the test's temporary HOME, which then cannot be
// removed and fails the test at cleanup. Only the Go caches are shared; every Brique state stays under the test HOME.
func keepGoCaches(t *testing.T) {
	t.Helper()
	output, err := exec.Command("go", "env", "GOMODCACHE", "GOCACHE").Output()
	if err != nil {
		return
	}
	values := strings.Split(strings.TrimSpace(string(output)), "\n")
	if len(values) != 2 {
		return
	}
	t.Setenv("GOMODCACHE", strings.TrimSpace(values[0]))
	t.Setenv("GOCACHE", strings.TrimSpace(values[1]))
}
