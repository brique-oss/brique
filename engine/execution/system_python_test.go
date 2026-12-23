/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"errors"
	"reflect"
	"testing"
)

func pathTable(found map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if file, ok := found[name]; ok {
			return file, nil
		}
		return "", errors.New("not found")
	}
}

// anyRecentPython says every interpreter is a Python 3.13.
func anyRecentPython([]string) (int, int, bool) { return 3, 13, true }

// A Python wrapper without a virtual environment names "python3": on Windows that is the Microsoft Store alias.
func TestSystemPythonOnWindowsIsThePyLauncherNeverTheStoreAlias(t *testing.T) {
	store := `C:\Users\a\AppData\Local\Microsoft\WindowsApps\python3.exe`
	got, _ := systemPythonCommand("windows", pathTable(map[string]string{"py": `C:\Windows\py.exe`, "python3": store}), anyRecentPython, []string{"python3", "main.py"})
	if !reflect.DeepEqual(got, []string{`C:\Windows\py.exe`, "-3", "main.py"}) {
		t.Fatalf("got %v", got)
	}
	got, _ = systemPythonCommand("windows", pathTable(map[string]string{"python3": store, "python": `C:\Python313\python.exe`}), anyRecentPython, []string{"python3", "main.py"})
	if !reflect.DeepEqual(got, []string{`C:\Python313\python.exe`, "main.py"}) {
		t.Fatalf("got %v", got)
	}
	// any other program is left as written
	for _, goos := range []string{"linux", "darwin", "windows"} {
		if got, err := systemPythonCommand(goos, pathTable(map[string]string{"py": "py"}), anyRecentPython, []string{"node", "main.js"}); err != nil || !reflect.DeepEqual(got, []string{"node", "main.js"}) {
			t.Fatalf("%s: got %v, %v", goos, got, err)
		}
	}
}
