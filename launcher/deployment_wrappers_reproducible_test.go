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
	"strings"
	"testing"
)

// A Python environment is installed with Python's own CFLAGS followed by -g0: a package compiled from its sources keeps
// its optimization and records no build directory, so two builds give the same Wrapper inventory.
func TestAPythonEnvironmentIsCompiledWithoutDebugInformation(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the preparation runs in the Linux builder image")
	}
	bin, work := t.TempDir(), t.TempDir()
	record := filepath.Join(work, "pip")
	// The fake python3 answers the sysconfig query and records what pip receives.
	fake := "#!/bin/sh\nif [ \"$1\" = -c ]; then printf '%s\\n' '-DNDEBUG -g -O3 -Wall'; exit 0; fi\n" +
		"printf 'CFLAGS=%s\\nargs=%s\\n' \"$CFLAGS\" \"$*\" > " + shellArgument(record) + "\n"
	if err := os.WriteFile(filepath.Join(bin, "python3"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	env := &localWrapperEnvironment{}
	if err := env.run(context.Background(), work, pythonEnvironmentInstall, "/out/envs/prolog", "/src/requirements.txt"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	if !strings.Contains(got, "CFLAGS=-DNDEBUG -g -O3 -Wall -g0\n") ||
		!strings.Contains(got, "--target /out/envs/prolog -r /src/requirements.txt") {
		t.Fatalf("pip ran with:\n%s", got)
	}
}
