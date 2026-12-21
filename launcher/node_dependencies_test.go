//go:build !windows

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Instance creation installs the npm dependencies of the instance: the editor takes Electron from them.

// fakeNPM makes lookNPM find a script that records its working directory and arguments, then exits
// with the given code.
func fakeNPM(t *testing.T, exitCode string) string {
	t.Helper()
	directory := t.TempDir()
	record := filepath.Join(directory, "calls")
	script := "#!/bin/sh\necho \"$(pwd -P) $*\" >> '" + record + "'\necho 'npm output'\nexit " + exitCode + "\n"
	npm := filepath.Join(directory, "npm")
	if err := os.WriteFile(npm, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	previous := lookNPM
	lookNPM = func() (string, error) { return npm, nil }
	t.Cleanup(func() { lookNPM = previous })
	return record
}

func instanceWithPackage(t *testing.T, lock bool) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "package.json"), []byte(`{"private":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if lock {
		if err := os.WriteFile(filepath.Join(directory, "package-lock.json"), []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

func calls(t *testing.T, record string) string {
	t.Helper()
	raw, err := os.ReadFile(record)
	if errors.Is(err, os.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func TestAnInstanceWithALockfileGetsExactlyItsLockedDependencies(t *testing.T) {
	record := fakeNPM(t, "0")
	instance := instanceWithPackage(t, true)
	if warnings := prepareNodeDependencies(context.Background(), instance); len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if got, want := calls(t, record), instance+" ci --no-audit --no-fund"; got != want {
		t.Fatalf("npm was called as %q, want %q", got, want)
	}
}

func TestAnInstanceWithoutALockfileGetsItsDependenciesInstalled(t *testing.T) {
	record := fakeNPM(t, "0")
	instance := instanceWithPackage(t, false)
	if warnings := prepareNodeDependencies(context.Background(), instance); len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if got, want := calls(t, record), instance+" install --no-audit --no-fund"; got != want {
		t.Fatalf("npm was called as %q, want %q", got, want)
	}
}

func TestAnInstanceWithoutPackageJSONNeedsNoNPM(t *testing.T) {
	record := fakeNPM(t, "0")
	if warnings := prepareNodeDependencies(context.Background(), t.TempDir()); len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if got := calls(t, record); got != "" {
		t.Fatalf("npm was called without a package.json: %q", got)
	}
}

func TestAFailedNPMInstallIsAWarningThatSaysWhatToRun(t *testing.T) {
	fakeNPM(t, "1")
	instance := instanceWithPackage(t, true)
	warnings := prepareNodeDependencies(context.Background(), instance)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "npm output") || !strings.Contains(warnings[0], "run npm ci in "+instance) {
		t.Fatalf("warnings: %v", warnings)
	}
}

func TestAMissingNPMIsAWarningThatSaysWhatToInstall(t *testing.T) {
	previous := lookNPM
	lookNPM = func() (string, error) { return "", errors.New("not found") }
	t.Cleanup(func() { lookNPM = previous })
	instance := instanceWithPackage(t, false)
	warnings := prepareNodeDependencies(context.Background(), instance)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "npm was not found; install Node.js") || !strings.Contains(warnings[0], "run npm install in "+instance) {
		t.Fatalf("warnings: %v", warnings)
	}
}

// The creation of an instance (and the activation of a folder) runs the step between the environments and
// the wrappers, and reports it.
func TestInstancePreparationInstallsTheNPMDependenciesAndReportsIt(t *testing.T) {
	record := fakeNPM(t, "0")
	instance := instanceWithPackage(t, true)
	root := filepath.Join(instance, "root")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	var stages []string
	result := prepareNewInstance(context.Background(), filepath.Join(instance, "no-brique-sec"), root, func(stage, _ string, _, _ int) {
		if len(stages) == 0 || stages[len(stages)-1] != stage {
			stages = append(stages, stage)
		}
	})
	if got := strings.Join(stages, ","); got != "mcp,environments,dependencies,wrappers" {
		t.Fatalf("stages: %s", got)
	}
	if !result.DependenciesReady || calls(t, record) != instance+" ci --no-audit --no-fund" {
		t.Fatalf("dependencies ready=%v, npm calls %q", result.DependenciesReady, calls(t, record))
	}
}
