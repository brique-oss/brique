/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDeploymentProbeChecksDestinationWithoutCreatingIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the remote probe uses a POSIX shell")
	}
	work, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	docker := filepath.Join(work, "docker")
	const shim = `#!/bin/sh
case "$1" in
  info) case "$3" in
      *DriverStatus*) if [ -e "$PWD/classic-store" ]; then printf '%s\n' '[["Backing Filesystem","extfs"]]'; else printf '%s\n' '[["driver-type","io.containerd.snapshotter.v1"]]'; fi ;;
      *) printf '%s\n' linux/x86_64 ;;
    esac ;;
  compose) printf '%s\n' 2.40.2 ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(docker, []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", work+string(os.PathListSeparator)+os.Getenv("PATH"))
	target := filepath.Join(work, "partner's $(touch unexpected) deploy")
	probe := func() (string, error) {
		command := exec.Command("sh", "-c", deploymentSSHCommand(deploymentTargetProbe, target))
		command.Dir = work
		out, err := command.CombinedOutput()
		return string(out), err
	}
	if output, err := probe(); err != nil || output != "linux/amd64\n2.40.2\n" {
		t.Fatalf("destination check: %v, %q", err, output)
	}
	for _, file := range []string{target, filepath.Join(work, "unexpected")} {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatalf("probe should not create %s: %v", file, err)
		}
	}
	// The image is built on the destination and named by its digest, which only the containerd image store gives.
	if err := os.WriteFile(filepath.Join(work, "classic-store"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if output, err := probe(); err == nil || !strings.Contains(output, "containerd image store") {
		t.Fatalf("classic image store: %v, %q", err, output)
	}
	if err := os.Remove(filepath.Join(work, "classic-store")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if output, err := probe(); err == nil || !strings.Contains(output, "already exists") {
		t.Fatalf("existing directory: %v, %q", err, output)
	}
}
