/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package shared

import (
	"os"
	"path/filepath"
	"testing"
)

// A destination is "/root" or a path below it; "/rootfoo" is a sibling name, not a context of this instance.
func TestDestinationContextIsRootOrBelowIt(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	for _, dir := range []string{root, filepath.Join(root, "x"), filepath.Join(root, "foo")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ContextDescriptorFilename), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for destination, want := range map[string]string{"/root": root, "/root/x": filepath.Join(root, "x"), "/root/foo": filepath.Join(root, "foo")} {
		if got, err := ResolveDestinationContextDir(RootContextID, root, destination); err != nil || got != want {
			t.Fatalf("%s resolved to %q, %v; want %q", destination, got, err, want)
		}
	}
	for _, destination := range []string{"/rootfoo", "/root..", "/root/../x", "root/x", ""} {
		if got, err := ResolveDestinationContextDir(RootContextID, root, destination); err == nil {
			t.Fatalf("%q was accepted as %q", destination, got)
		}
	}
}
