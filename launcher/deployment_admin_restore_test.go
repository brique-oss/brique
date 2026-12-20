/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// adminHostLauncher runs the generated ./admin of source, with a brique-admin that prints the launcher it was given,
// and returns that launcher.
func adminHostLauncher(t *testing.T, source string, environment ...string) string {
	t.Helper()
	command := exec.Command("/bin/sh", filepath.Join(source, "admin"), "backup", "restore")
	command.Env = append([]string{"PATH=/usr/bin:/bin"}, environment...)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("./admin: %v\n%s", err, output)
	}
	return strings.TrimSpace(string(output))
}

func adminDeployment(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]struct {
		content string
		mode    os.FileMode
	}{
		"admin":                {string(deploymentAdminScript(deployRequest{Alias: "bench", Image: "brique-local/bench@sha256:" + strings.Repeat("a", 64)})), 0o700},
		"deploy/brique-admin":  {"#!/bin/sh\nprintf '%s\\n' \"${BRIQUE_HOST_LAUNCHER:-none}\"\n", 0o700},
		"host/brique-launcher": {"#!/bin/sh\n", 0o700},
	}
	for name, file := range files {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(file.content), file.mode); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

func TestARestoreThroughAdminUsesTheLauncherOfItsDeployment(t *testing.T) {
	source := adminDeployment(t)
	destination := filepath.Join(t.TempDir(), "restored") // does not exist yet
	if got, want := adminHostLauncher(t, source, "BRIQUE_DEPLOY_DIR="+destination), filepath.Join(source, "host", "brique-launcher"); got != want {
		t.Fatalf("host launcher = %s, want %s", got, want)
	}
}

func TestAdminPrefersTheLauncherOfTheDeploymentWorkedOn(t *testing.T) {
	source, other := adminDeployment(t), adminDeployment(t)
	if got, want := adminHostLauncher(t, source, "BRIQUE_DEPLOY_DIR="+other), filepath.Join(other, "host", "brique-launcher"); got != want {
		t.Fatalf("host launcher = %s, want %s", got, want)
	}
	if got := adminHostLauncher(t, source, "BRIQUE_HOST_LAUNCHER=/opt/chosen/brique-launcher"); got != "/opt/chosen/brique-launcher" {
		t.Fatalf("an explicit host launcher was replaced by %s", got)
	}
}
