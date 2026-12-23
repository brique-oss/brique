/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"errors"
	"testing"
)

func TestWindowsBrowserPathFindsTheExecutableNotAShellName(t *testing.T) {
	env := map[string]string{`ProgramFiles`: `C:\Program Files`, `LOCALAPPDATA`: `C:\Users\a\AppData\Local`}
	installed := map[string]bool{
		`C:\Program Files\Mozilla Firefox\firefox.exe`:                       true,
		`C:\Users\a\AppData\Local\Google\Chrome\Application\chrome.exe`:      true,
		`C:\Users\a\AppData\Local\BraveSoftware\Brave-Browser\Application\x`: true,
	}
	noPath := func(string) (string, error) { return "", errors.New("not found") }
	find := func(browser string) string {
		return windowsBrowserPath(browser, func(k string) string { return env[k] }, func(f string) bool { return installed[f] }, noPath)
	}
	if got := find("firefox"); got != `C:\Program Files\Mozilla Firefox\firefox.exe` {
		t.Fatalf("firefox: %q", got)
	}
	if got := find("chrome"); got != `C:\Users\a\AppData\Local\Google\Chrome\Application\chrome.exe` {
		t.Fatalf("chrome per user: %q", got)
	}
	// Not installed: reported as such, not assumed present.
	if got := find("brave"); got != "" {
		t.Fatalf("brave is not installed, got %q", got)
	}
	onPath := windowsBrowserPath("chromium", func(string) string { return "" }, func(string) bool { return false },
		func(name string) (string, error) { return `D:\tools\` + name, nil })
	if onPath != `D:\tools\chromium.exe` {
		t.Fatalf("PATH fallback: %q", onPath)
	}
}
