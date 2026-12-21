/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"brique_engine/deploy"
)

// servedAdmin runs the carried deploy/brique-admin for deploymentDirectory, with a docker stub whose Compose project
// has a brique container serving served ("" for no container). It returns the output, the error and the docker calls.
func servedAdmin(t *testing.T, deploymentDirectory, served string, arguments ...string) (string, error, string) {
	t.Helper()
	tools := t.TempDir()
	recipes := filepath.Join(tools, "deploy")
	if err := fs.WalkDir(deploy.Files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := deploy.Files.ReadFile(name)
		if err != nil {
			return err
		}
		path := filepath.Join(recipes, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return err
		}
		return os.WriteFile(path, raw, 0o700)
	}); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(tools, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(tools, "docker.log")
	stub := `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_DOCKER_LOG"
case "$1" in
    ps) [ -z "$FAKE_SERVED" ] || echo c0ffee ;;
    inspect) printf 'PATH=/usr/bin\nBRIQUE_DEPLOY_DIR=%s\n' "$FAKE_SERVED" ;;
    compose) echo '{"state":"ready"}' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(stub), 0o700); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("/bin/sh", append([]string{filepath.Join(recipes, "brique-admin")}, arguments...)...)
	command.Env = []string{"PATH=" + bin + ":/usr/bin:/bin", "FAKE_DOCKER_LOG=" + log, "FAKE_SERVED=" + served,
		"BRIQUE_DEPLOY_DIR=" + deploymentDirectory, "BRIQUE_PROJECT=brique-test-0123abcd"}
	output, err := command.CombinedOutput()
	calls, _ := os.ReadFile(log)
	return string(output), err, string(calls)
}

// composed tells whether the docker calls include a Compose command.
func composed(calls string) bool {
	for _, line := range strings.Split(calls, "\n") {
		if strings.HasPrefix(line, "compose ") {
			return true
		}
	}
	return false
}

// A deployment restored beside its source is driven by the source's ./admin with BRIQUE_DEPLOY_DIR, and so shares
// its Compose project. While the source's containers exist, ./admin refuses to act through them: start reused the
// source's container (compose up --no-recreate) and status then reported the source as the restored deployment.
func TestAdminRefusesContainersServingAnotherDeploymentDirectory(t *testing.T) {
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(filepath.Dir(directory), "source")
	for _, command := range [][]string{{"status"}, {"logs", "--component", "launcher"}} {
		name := strings.Join(command, " ")
		output, err, calls := servedAdmin(t, directory, source, command...)
		if err == nil || !strings.Contains(output, "serves "+source+", not "+directory) {
			t.Fatalf("%s with the source's containers: %v\n%s", name, err, output)
		}
		if composed(calls) {
			t.Fatalf("%s acted through the source's containers: %s", name, calls)
		}
		if output, err, calls := servedAdmin(t, directory, directory, command...); err != nil || !composed(calls) {
			t.Fatalf("%s with its own containers: %v\n%s\n%s", name, err, output, calls)
		}
		if output, err, calls := servedAdmin(t, directory, "", command...); err != nil || !composed(calls) {
			t.Fatalf("%s without containers: %v\n%s\n%s", name, err, output, calls)
		}
	}
}
