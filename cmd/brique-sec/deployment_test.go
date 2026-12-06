//go:build unix

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"brique_engine/engine/security/activation"
	"brique_engine/engine/security/hostdir"
	"brique_engine/engine/security/secadmin"
)

func TestOfflineDeploymentSecurityStagesPolicyAndProtectsSecrets(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	config := &deployedSecurity{mode: "provision", root: root, machine: filepath.Join(t.TempDir(), "machine")}
	run := func(args ...string) (int, string) {
		t.Helper()
		var output bytes.Buffer
		code := runAdmin(args, &output, &output, config)
		return code, output.String()
	}
	if code, output := run("init", "--instance", "deployment"); code != 0 {
		t.Fatalf("provision: %d %s", code, output)
	}
	dir := &secadmin.Dir{Root: config.machine, PolicyRoot: hostdir.PolicyDirectory(root)}
	identity, err := dir.Identity()
	if err != nil {
		t.Fatal(err)
	}
	config.mode, config.keyID = "offline", identity.MessageKeyID
	for _, args := range [][]string{{"init", "--instance", "other"}, {"apply", "--dir=/tmp"}, {"status", "--root", "/tmp"}} {
		if code, _ := run(args...); code == 0 {
			t.Fatalf("accepted fixed-role override: %v", args)
		}
	}
	previousInput := stdin
	t.Cleanup(func() { stdin = previousInput })
	const secret = "standalone-test-value"
	stdin = strings.NewReader(secret)
	if code, output := run("secret", "add", "service_key"); code != 0 || strings.Contains(output, secret) {
		t.Fatalf("secret registration failed or printed its value: code=%d", code)
	}
	if code, output := run("secret", "list"); code != 0 || strings.Contains(output, secret) || !strings.Contains(output, "service_key") {
		t.Fatalf("secret listing failed or printed a value: code=%d", code)
	}
	if code, output := run("apply", "--force", "--reload"); code != 0 || !strings.Contains(output, "requested for the next start") {
		t.Fatalf("offline apply: %d %s", code, output)
	}
	request, found, err := activation.ReadRequest(config.machine, nil)
	if err != nil || !found || request.Generation != "g000002" {
		t.Fatalf("saved activation request = %#v, %t, %v", request, found, err)
	}
	active, err := dir.ActiveGeneration()
	if err != nil || active != nil {
		t.Fatalf("offline command wrote active state: %#v, %v", active, err)
	}
	if code, output := run("status"); code != 0 || !strings.Contains(output, "Requested generation: g000002") {
		t.Fatalf("status: %d %s", code, output)
	}

	config.keyID = "bk1_" + strings.Repeat("A", 43)
	if code, output := run("apply", "--force"); code == 0 || !strings.Contains(output, "fingerprint") {
		t.Fatalf("apply with mismatched identity: %d %s", code, output)
	}
	if code, output := run("key", "show"); code != 0 || !strings.Contains(output, identity.MessageKeyID) {
		t.Fatalf("identity still needs to be diagnosable: %d %s", code, output)
	}
}
