/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func versionsOf(table map[string][2]int) func([]string) (int, int, bool) {
	return func(command []string) (int, int, bool) {
		v, ok := table[strings.Join(command, " ")]
		return v[0], v[1], ok
	}
}

func TestPythonInterpreterSkipsAPythonOlderThan310(t *testing.T) {
	look := fakeLookPath(map[string]string{"python3": "/usr/bin/python3", "python3.13": "/opt/homebrew/bin/python3.13"})
	got, err := pythonInterpreter("darwin", look, versionsOf(map[string][2]int{
		"/usr/bin/python3": {3, 9}, "/opt/homebrew/bin/python3.13": {3, 13},
	}))
	if err != nil || !reflect.DeepEqual(got, []string{"/opt/homebrew/bin/python3.13"}) {
		t.Fatalf("got %v, %v; want python3.13 past the Python 3.9 of the system", got, err)
	}
	got, err = pythonInterpreter("linux", look, versionsOf(map[string][2]int{
		"/usr/bin/python3": {3, 11}, "/opt/homebrew/bin/python3.13": {3, 13},
	}))
	if err != nil || !reflect.DeepEqual(got, []string{"/usr/bin/python3"}) {
		t.Fatalf("got %v, %v; a python3 recent enough stays the choice", got, err)
	}
}

func TestPythonInterpreterRefusesOnlyOldPythons(t *testing.T) {
	_, err := pythonInterpreter("darwin", fakeLookPath(map[string]string{"python3": "/usr/bin/python3"}),
		versionsOf(map[string][2]int{"/usr/bin/python3": {3, 9}}))
	if err == nil || !strings.Contains(err.Error(), "Python 3.10 or newer is required") || !strings.Contains(err.Error(), "/usr/bin/python3 is Python 3.9") {
		t.Fatalf("got %v", err)
	}
	_, err = pythonInterpreter("windows", fakeLookPath(map[string]string{"py": `C:\Windows\py.exe`}),
		versionsOf(map[string][2]int{`C:\Windows\py.exe -3`: {3, 9}}))
	if err == nil || !strings.Contains(err.Error(), "Python 3.10 or newer is required") {
		t.Fatalf("got %v", err)
	}
}

func TestParsePythonVersion(t *testing.T) {
	for text, want := range map[string][2]int{"3.13": {3, 13}, "3.9.6": {3, 9}, "3.10.0": {3, 10}} {
		major, minor, ok := parsePythonVersion(text)
		if !ok || major != want[0] || minor != want[1] {
			t.Fatalf("%q: got %d.%d %v", text, major, minor, ok)
		}
	}
	if _, _, ok := parsePythonVersion("Python"); ok {
		t.Fatal("no version in the text")
	}
}

func TestAVenvMadeWithPython39IsRefusedAndKept(t *testing.T) {
	directory := t.TempDir()
	venv := filepath.Join(directory, "venv")
	if err := os.MkdirAll(venv, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(venv, "pyvenv.cfg"), []byte("home = /usr/bin\ninclude-system-site-packages = false\nversion = 3.9.6\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := buildPythonEnvironment(context.Background(), directory, filepath.Join(directory, "requirements.txt"))
	if err == nil || !strings.Contains(err.Error(), "made with Python 3.9") || !strings.Contains(err.Error(), "delete it") {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(venv, "pyvenv.cfg")); err != nil {
		t.Fatal("the venv of the user must be kept")
	}
}
