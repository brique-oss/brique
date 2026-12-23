/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"errors"
	"testing"
)

func lookPathTable(found map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if file, ok := found[name]; ok {
			return file, nil
		}
		return "", errors.New("not found")
	}
}

func TestPOSIXShellOnWindowsIsTheShOfGitForWindows(t *testing.T) {
	files := map[string]bool{`D:\Tools\Git\bin\sh.exe`: true, `C:\Program Files\Git\bin\sh.exe`: true}
	exists := func(file string) bool { return files[file] }
	env := func(key string) string { return map[string]string{"ProgramFiles": `C:\Program Files`}[key] }

	// Next to git.exe first, wherever Git is installed.
	shell, err := findPOSIXShell("windows", env, exists, lookPathTable(map[string]string{"git.exe": `D:\Tools\Git\cmd\git.exe`}))
	if err != nil || shell.path != `D:\Tools\Git\bin\sh.exe` {
		t.Fatalf("got %+v, %v", shell, err)
	}
	if shell.scriptPath(`C:\Users\a\AppData\Local\brique\build-1`) != "C:/Users/a/AppData/Local/brique/build-1" {
		t.Fatal("a Windows path must reach the shell with forward slashes")
	}
	if len(shell.env) == 0 || shell.env[0] != "MSYS_NO_PATHCONV=1" {
		t.Fatalf("container paths must not be rewritten by MSYS: %v", shell.env)
	}

	// Then its usual installation place.
	shell, err = findPOSIXShell("windows", env, exists, lookPathTable(nil))
	if err != nil || shell.path != `C:\Program Files\Git\bin\sh.exe` {
		t.Fatalf("got %+v, %v", shell, err)
	}

	// The bash of System32 is WSL: never taken. Nothing else: a clear message.
	_, err = findPOSIXShell("windows", func(string) string { return "" }, func(string) bool { return true },
		lookPathTable(map[string]string{"sh.exe": `C:\Windows\System32\bash.exe`}))
	if !errors.Is(err, errNoPOSIXShell) {
		t.Fatalf("got %v", err)
	}
}

func TestPOSIXShellElsewhereIsShUnchanged(t *testing.T) {
	shell, err := findPOSIXShell("linux", nil, nil, lookPathTable(map[string]string{"sh": "/bin/sh"}))
	if err != nil || shell.path != "/bin/sh" || shell.env != nil || shell.scriptPath(`/a\b`) != `/a\b` {
		t.Fatalf("got %+v, %v", shell, err)
	}
}
