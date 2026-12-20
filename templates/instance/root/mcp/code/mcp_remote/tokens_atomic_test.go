/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The token list goes through the library's single atomic write (review X7-05):
// a leftover at a fixed temporary name does not block a revocation.
func TestTheTokenListUsesTheSingleAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, tokensFile)
	if err := os.Mkdir(path+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeTokenFile(dir, path, &tokenFile{Format: tokensFormat}); err != nil {
		t.Fatalf("token list: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("token list file: %v %v", info, err)
	}
	if file, err := readTokenFile(path); err != nil || file.Format != tokensFormat {
		t.Fatalf("token list read back: %v", err)
	}
}
