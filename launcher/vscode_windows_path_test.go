/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"errors"
	"testing"
)

func TestWindowsVSCodePathFollowsTheCodeCommandThenTheInstallers(t *testing.T) {
	installed := map[string]bool{
		`D:\VS Code\Code.exe`: true,
		`C:\Users\a\AppData\Local\Programs\Microsoft VS Code\Code.exe`: true,
	}
	exists := func(file string) bool { return installed[file] }
	env := func(key string) string { return map[string]string{"LOCALAPPDATA": `C:\Users\a\AppData\Local`}[key] }
	none := func(string) (string, error) { return "", errors.New("not found") }

	cli := func(name string) (string, error) {
		if name == "code" {
			return `D:\VS Code\bin\code.cmd`, nil
		}
		return "", errors.New("not found")
	}
	if got := windowsVSCodePath(env, exists, cli); got != `D:\VS Code\Code.exe` {
		t.Fatalf("next to code.cmd: %q", got)
	}
	if got := windowsVSCodePath(env, exists, none); got != `C:\Users\a\AppData\Local\Programs\Microsoft VS Code\Code.exe` {
		t.Fatalf("user installer: %q", got)
	}
	if got := windowsVSCodePath(func(string) string { return "" }, exists, none); got != "" {
		t.Fatalf("not installed: %q", got)
	}
}
