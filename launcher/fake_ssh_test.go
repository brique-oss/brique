/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// fakeSSH puts on PATH an ssh that runs the remote command on this computer, as the destination would: the last
// argument is the command, the arguments before it are ssh's own options and the host. body, when given, replaces
// that behaviour (for instance to fail at once). A temporary directory then stands for the server.
func fakeSSH(t *testing.T, body string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is a shell script")
	}
	if body == "" {
		body = `for last; do :; done
exec sh -c "$last"`
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}
