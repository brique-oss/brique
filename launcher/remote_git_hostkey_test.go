/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGitDocker answers the two docker runs of connectGitSSH: ssh-keyscan prints the keys in $FAKE_HOST_KEYS (one per
// line), ssh-keygen -l prints, for each line of the file it reads, the fingerprint SHA256:<key> (keys are 43
// characters long, like a real SHA-256 fingerprint).
func fakeGitDocker(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	script := `#!/bin/sh
src=; file=; keyscan=; for arg; do
  case "$arg" in
    type=bind,src=*) src=${arg#type=bind,src=}; src=${src%%,*} ;;
    /credential/*) file=${arg#/credential/} ;;
    ssh-keyscan) keyscan=1 ;;
  esac
done
if [ -n "$keyscan" ]; then printf '%s\n' "$FAKE_HOST_KEYS" | sed 's/^/git.example ssh-ed25519 /'; exit 0; fi
case " $* " in *" -l "*) awk '{print "256 SHA256:" $3 " git.example (ED25519)"}' "$src/$file" ;; esac
`
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The Git host's SSH key is recorded only once the person confirmed its fingerprint; it is kept afterwards, and a host
// that offers another key is refused (review F-08).
func TestTheGitHostKeyIsConfirmedThenKeptAndAChangeIsRefused(t *testing.T) {
	fakeSSH(t, "")
	fakeGitDocker(t)
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(directory, "git-credential")
	if err := os.MkdirAll(credential, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "admin"), []byte("export BRIQUE_GIT_IMAGE='brique-git:1'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// The deploy key exists already: the fake docker does not generate one.
	if err := os.WriteFile(filepath.Join(credential, "deploy_key"), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := deploymentTarget{Host: "deploy@example.org", Directory: directory}
	first, second := strings.Repeat("A", 43), strings.Repeat("B", 43)
	connect := func(confirmed string) (string, error) {
		out, err := sshScript(context.Background(), target, nil, connectGitSSH, "git.example", "22", confirmed)
		return strings.TrimSpace(string(out)), err
	}
	recorded := func() string { raw, _ := os.ReadFile(filepath.Join(credential, "known_hosts")); return string(raw) }

	t.Setenv("FAKE_HOST_KEYS", first)
	if out, err := connect(""); err != nil || out != "confirm SHA256:"+first || recorded() != "" {
		t.Fatalf("first connection = %q, %v, recorded %q: it must ask, not record", out, err, recorded())
	}
	if out, err := connect("SHA256:" + second); err != nil || !strings.HasPrefix(out, "confirm ") || recorded() != "" {
		t.Fatalf("another fingerprint confirmed = %q, %v, recorded %q", out, err, recorded())
	}
	if out, err := connect("SHA256:" + first); err != nil || out != "" || !strings.Contains(recorded(), first) {
		t.Fatalf("confirmed connection = %q, %v, recorded %q", out, err, recorded())
	}
	before := recorded()
	if _, err := connect(""); err != nil || recorded() != before {
		t.Fatalf("connecting again changed the recorded key: %v", err)
	}
	t.Setenv("FAKE_HOST_KEYS", second)
	if _, err := connect("SHA256:" + second); err == nil || !strings.Contains(err.Error(), "changed") || recorded() != before {
		t.Fatalf("a changed host key was accepted: %v, recorded %q", err, recorded())
	}
	if _, err := os.Stat(filepath.Join(credential, "known_hosts.new")); !os.IsNotExist(err) {
		t.Fatalf("the scanned keys were left behind: %v", err)
	}
}
