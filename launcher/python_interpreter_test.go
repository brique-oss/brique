/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func fakeLookPath(found map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if file, ok := found[name]; ok {
			return file, nil
		}
		return "", errors.New("not found")
	}
}

// recentPython says every interpreter is a Python 3.13.
func recentPython([]string) (int, int, bool) { return 3, 13, true }

func TestPythonInterpreterPrefersThePyLauncherOnWindows(t *testing.T) {
	got, err := pythonInterpreter("windows", fakeLookPath(map[string]string{
		"py":      `C:\Windows\py.exe`,
		"python3": `C:\Python312\python3.exe`,
	}), recentPython)
	if err != nil || !reflect.DeepEqual(got, []string{`C:\Windows\py.exe`, "-3"}) {
		t.Fatalf("got %v, %v; want the py launcher with -3", got, err)
	}
}

func TestPythonInterpreterSkipsTheMicrosoftStoreAliases(t *testing.T) {
	store := `C:\Users\a\AppData\Local\Microsoft\WindowsApps\`
	_, err := pythonInterpreter("windows", fakeLookPath(map[string]string{"python3": store + "python3.exe", "python": store + "python.exe"}), recentPython)
	if err == nil || !strings.Contains(err.Error(), "no Python 3 was found") {
		t.Fatalf("a Store alias must not count as Python, got %v", err)
	}
	got, err := pythonInterpreter("windows", fakeLookPath(map[string]string{"python3": store + "python3.exe", "python": `C:\Python312\python.exe`}), recentPython)
	if err != nil || !reflect.DeepEqual(got, []string{`C:\Python312\python.exe`}) {
		t.Fatalf("got %v, %v; want the real python after the alias", got, err)
	}
}

func TestPythonInterpreterElsewhereIsPython3ThenPython(t *testing.T) {
	got, err := pythonInterpreter("linux", fakeLookPath(map[string]string{"py": "/usr/bin/py", "python3": "/usr/bin/python3"}), recentPython)
	if err != nil || !reflect.DeepEqual(got, []string{"/usr/bin/python3"}) {
		t.Fatalf("got %v, %v; want python3", got, err)
	}
	if _, err := pythonInterpreter("darwin", fakeLookPath(nil), recentPython); err == nil || err.Error() != "python3 was not found" {
		t.Fatalf("got %v", err)
	}
	if pythonVenvHint("windows") != "py -3" || pythonVenvHint("linux") != "python3" {
		t.Fatal("the manual venv hint must follow the platform")
	}
}
