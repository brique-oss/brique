// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

//go:build unix

package wrapper

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// Files a wrapper writes are readable by their owner only (Wrapper.md section 14.1.5, vector V9).

func withUmask022(t *testing.T) {
	t.Helper()
	previous := syscall.Umask(0o022)
	t.Cleanup(func() { syscall.Umask(previous) })
}

func TestAnAtomicWriteIsPrivateToItsOwner(t *testing.T) {
	withUmask022(t)
	target := filepath.Join(t.TempDir(), "state.json")
	if err := WriteAtomic(target, []byte(`{"a":1}`)); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode %o", mode)
	}
}

func TestATransitFileIsPrivateToItsOwner(t *testing.T) {
	withUmask022(t)
	r := testTransitRuntime(t)
	ref, err := r.transit.writeFile([]byte(`{"large":true}`), "json")
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(ref["@file"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("mode %o", mode)
	}
}
