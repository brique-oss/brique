/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// The creation shows what the access policy compiler warns about, read from `brique-sec compile`, and shows nothing
// when brique-sec cannot tell: the notes inform, they never block a creation.
func TestCreationReadsThePolicyNotesOfBriqueSec(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script stand-in for brique-sec")
	}
	directory := t.TempDir()
	fake := filepath.Join(directory, "brique-sec")
	script := "#!/bin/sh\n[ \"$1\" = --root ] && [ \"$3\" = compile ] || exit 2\n" +
		"echo 'warning: principal \"local.ui\" holds define on /root/**: it can define capacities'\n" +
		"echo 'Policy compiled: revision 1'\n" +
		"echo 'warning: principal \"local.ui\" holds control on /root/**: it can stop and restart contexts'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	got := policyNotes(context.Background(), fake, directory)
	want := []string{`principal "local.ui" holds define on /root/**: it can define capacities`,
		`principal "local.ui" holds control on /root/**: it can stop and restart contexts`}
	if !slices.Equal(got, want) {
		t.Fatalf("notes = %q, want %q", got, want)
	}
	failing := filepath.Join(directory, "failing")
	if err := os.WriteFile(failing, []byte("#!/bin/sh\necho 'warning: x'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if notes := policyNotes(context.Background(), failing, directory); notes != nil {
		t.Fatalf("a failing brique-sec gave notes: %q", notes)
	}
	if notes := policyNotes(context.Background(), "", directory); notes != nil {
		t.Fatalf("no brique-sec gave notes: %q", notes)
	}
}
