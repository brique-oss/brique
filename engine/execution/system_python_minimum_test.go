/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"reflect"
	"strings"
	"testing"
)

// A Python wrapper without a virtual environment runs on a Python 3.10 or newer, the one the Launcher takes for the
// virtual environments: on macOS python3 is often the 3.9 of the system.
func TestSystemPythonIsAPython310OrNewer(t *testing.T) {
	look := pathTable(map[string]string{"python3": "/usr/bin/python3", "python3.13": "/opt/homebrew/bin/python3.13"})
	version := func(command []string) (int, int, bool) {
		if command[0] == "/usr/bin/python3" {
			return 3, 9, true
		}
		return 3, 13, true
	}
	for _, goos := range []string{"darwin", "linux"} {
		got, err := systemPythonCommand(goos, look, version, []string{"python3", "-u", "main.py"})
		if err != nil || !reflect.DeepEqual(got, []string{"/opt/homebrew/bin/python3.13", "-u", "main.py"}) {
			t.Fatalf("%s: got %v, %v; want python3.13 past the Python 3.9", goos, got, err)
		}
	}
}

func TestSystemPythonRefusesToStartOnAnOldPython(t *testing.T) {
	_, err := systemPythonCommand("darwin", pathTable(map[string]string{"python3": "/usr/bin/python3"}),
		func([]string) (int, int, bool) { return 3, 9, true }, []string{"python3", "main.py"})
	if err == nil || !strings.Contains(err.Error(), "Python 3.10 or newer is required") {
		t.Fatalf("got %v", err)
	}
}
