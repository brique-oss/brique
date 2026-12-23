/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// Package python finds the Python that the instance runs: a Python 3.10 or newer, the same for the Launcher (to make the
// virtual environments) and for the engine (to run a Python wrapper that has no virtual environment).
package python

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Interpreter is the command that starts a Python 3.10 or newer, to create a virtual environment or to run a Python
// wrapper that has none: the first candidate whose version is high enough. On Windows the py launcher comes first: python3.exe and python.exe under
// WindowsApps are Microsoft Store aliases that open the Store instead of running Python, so they are never taken.
// Elsewhere python3, then python3.14 down to python3.10, then python.
func Interpreter(goos string, lookPath func(string) (string, error), version func([]string) (int, int, bool)) ([]string, error) {
	var candidates [][]string
	if goos == "windows" {
		if launcher, err := lookPath("py"); err == nil {
			candidates = append(candidates, []string{launcher, "-3"})
		}
	}
	// python3 first (the user's choice), then the versioned names, newest first: on macOS python3 is often the 3.9 of
	// the system and a newer Python is only python3.1x.
	names := []string{"python3", "python3.14", "python3.13", "python3.12", "python3.11", "python3.10", "python"}
	if goos == "windows" {
		names = []string{"python3", "python"}
	}
	seen := map[string]bool{}
	for _, name := range names {
		found, err := lookPath(name)
		if err != nil || seen[found] || (goos == "windows" && IsWindowsAppsAlias(found)) {
			continue
		}
		seen[found] = true
		candidates = append(candidates, []string{found})
	}
	var old []string
	for _, candidate := range candidates {
		major, minor, ok := version(candidate)
		if !ok {
			continue
		}
		if major == 3 && minor >= MinimumMinor {
			return candidate, nil
		}
		old = append(old, fmt.Sprintf("%s is Python %d.%d", strings.Join(candidate, " "), major, minor))
	}
	if len(old) > 0 {
		return nil, fmt.Errorf("Python 3.%d or newer is required (%s): install a newer Python (python.org; on macOS also brew install python)", MinimumMinor, strings.Join(old, ", "))
	}
	if goos == "windows" {
		return nil, errors.New("no Python 3 was found (neither the py launcher nor python on PATH; the Microsoft Store aliases do not count)")
	}
	return nil, errors.New("python3 was not found")
}

// MinimumMinor is the oldest Python 3 the environments support (Python 3.10: the maintained LiteLLM needs it).
const MinimumMinor = 10

// probeVersion runs the interpreter to read its version.
func probeVersion(command []string) (int, int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, command[0], append(command[1:], "-c", "import sys;print('%d.%d'%sys.version_info[:2])")...).Output()
	if err != nil {
		return 0, 0, false
	}
	return ParseVersion(strings.TrimSpace(string(out)))
}

// ParseVersion reads "3.13" or "3.13.8".
func ParseVersion(text string) (int, int, bool) {
	parts := strings.Split(text, ".")
	if len(parts) < 2 {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])
	return major, minor, err1 == nil && err2 == nil
}

// Version runs the interpreter to read its version, once for a given file as long as that file does not change.
func Version(command []string) (int, int, bool) {
	key := strings.Join(command, "\x00")
	if info, err := os.Stat(command[0]); err == nil {
		key += "\x00" + info.ModTime().String() + "\x00" + strconv.FormatInt(info.Size(), 10)
	}
	if known, ok := versions.Load(key); ok {
		v := known.([3]int)
		return v[0], v[1], v[2] == 1
	}
	major, minor, ok := probeVersion(command)
	found := 0
	if ok {
		found = 1
	}
	versions.Store(key, [3]int{major, minor, found})
	return major, minor, ok
}

var versions sync.Map

// IsWindowsAppsAlias says whether file is a Microsoft Store alias (it opens the Store instead of running Python).
func IsWindowsAppsAlias(file string) bool {
	return strings.Contains(strings.ToLower(strings.ReplaceAll(file, "/", `\`)), `\microsoft\windowsapps\`)
}
