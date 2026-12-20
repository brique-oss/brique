/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"brique_engine/deploy"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeTooling(t *testing.T, directory, version string) {
	t.Helper()
	for _, name := range []string{"deploy/compose.yaml", "deploy/brique-admin", "proxy/Caddyfile", "host/brique-launcher"} {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(version+" "+name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func toolingVersion(t *testing.T, directory, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(directory, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.Fields(string(raw))[0]
}

// An Update keeps the tooling in place until its switch succeeds: when it stops before a transition was staged, the
// previous scripts, recipes, proxy configuration and maintenance launcher come back; while a transition is pending,
// its recovery is the one that puts them back (review F-09).
func TestAnUpdateThatStopsPutsThePreviousToolingBack(t *testing.T) {
	fakeSSH(t, "")
	entry := fakeDeployment(t, "exit 0")
	target := entry.target()
	directory := target.Directory
	writeTooling(t, directory, "old")
	ctx := context.Background()

	if err := keepPreviousTooling(ctx, target); err != nil {
		t.Fatal(err)
	}
	writeTooling(t, directory, "new")
	restorePreviousTooling(ctx, target)
	for _, name := range []string{"deploy/compose.yaml", "deploy/brique-admin", "proxy/Caddyfile", "host/brique-launcher"} {
		if version := toolingVersion(t, directory, name); version != "old" {
			t.Fatalf("%s is %s after a stopped Update, want the previous one", name, version)
		}
	}
	if _, err := os.Stat(filepath.Join(directory, ".tooling-previous")); !os.IsNotExist(err) {
		t.Fatalf("the copy stays after the restore: %v", err)
	}

	// A copy left by an Update that stopped without restoring is the tooling of the running image.
	if err := keepPreviousTooling(ctx, target); err != nil {
		t.Fatal(err)
	}
	writeTooling(t, directory, "new")
	if err := keepPreviousTooling(ctx, target); err != nil {
		t.Fatal(err)
	}
	if version := toolingVersion(t, directory, ".tooling-previous/deploy/compose.yaml"); version != "old" {
		t.Fatalf("a second Update keeps %s as the previous tooling, want the one of the running image", version)
	}
	restorePreviousTooling(ctx, target)

	// A pending transition: the Update is refused, and its recovery, not the Launcher, restores.
	if err := keepPreviousTooling(ctx, target); err != nil {
		t.Fatal(err)
	}
	writeTooling(t, directory, "new")
	if err := os.MkdirAll(filepath.Join(directory, "launcher"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "launcher", "runtime-transition.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	restorePreviousTooling(ctx, target)
	if version := toolingVersion(t, directory, "deploy/compose.yaml"); version != "new" {
		t.Fatal("the Launcher restored the tooling under a pending transition")
	}
	if err := keepPreviousTooling(ctx, target); err == nil {
		t.Fatal("an Update started over a pending runtime transition")
	}
}

// runtime recover boots the previous image with the recipes and proxy configuration it was installed with, and puts
// the previous maintenance launcher back once the transition is finished (review F-09).
func TestRuntimeRecoverBootsThePreviousImageWithItsTooling(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	directory := t.TempDir()
	writeTooling(t, directory, "old")
	previous := filepath.Join(directory, ".tooling-previous")
	if err := os.MkdirAll(previous, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"deploy", "proxy", "host"} {
		if err := os.Rename(filepath.Join(directory, name), filepath.Join(previous, name)); err != nil {
			t.Fatal(err)
		}
	}
	writeTooling(t, directory, "new")
	maintenance := filepath.Join(t.TempDir(), "brique-maintenance.sh")
	raw, err := deploy.Files.ReadFile("brique-maintenance.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(maintenance, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// The containers and the maintenance launcher are stubs: boot_transition notes the recipes it boots with,
	// finish_transition the maintenance launcher that finishes the transition.
	script := `set -eu
. "$1"
record() { :; }
detach_proxy() { :; }
compose() { :; }
host_launcher() { echo stopped; }
boot_transition() { cut -d" " -f1 "$BRIQUE_DEPLOY_DIR/deploy/compose.yaml" > "$BRIQUE_DEPLOY_DIR/booted-with"; cut -d" " -f1 "$BRIQUE_DEPLOY_DIR/proxy/Caddyfile" >> "$BRIQUE_DEPLOY_DIR/booted-with"; }
finish_transition() { cut -d" " -f1 "$BRIQUE_DEPLOY_DIR/host/brique-launcher" > "$BRIQUE_DEPLOY_DIR/finished-with"; }
runtime_recover
`
	command := exec.Command("sh", "-c", script, "sh", maintenance)
	command.Env = append(os.Environ(), "BRIQUE_DEPLOY_DIR="+directory)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("runtime_recover: %v\n%s", err, output)
	}
	if booted := toolingVersion(t, directory, "booted-with"); booted != "old" || !strings.Contains(string(mustRead(t, directory, "booted-with")), "old\nold") {
		t.Fatalf("the previous image booted with %q, want the previous recipes and proxy configuration", mustRead(t, directory, "booted-with"))
	}
	if finished := toolingVersion(t, directory, "finished-with"); finished != "new" {
		t.Fatalf("the transition was finished by the %s maintenance launcher, want the one that staged it", finished)
	}
	if version := toolingVersion(t, directory, "host/brique-launcher"); version != "old" {
		t.Fatalf("the maintenance launcher is %s after the recovery, want the previous one", version)
	}
	if _, err := os.Stat(previous); !os.IsNotExist(err) {
		t.Fatalf("the copy stays after the recovery: %v", err)
	}
}

func mustRead(t *testing.T, directory, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(directory, name))
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// identityActivate is identity_activate of the carried deploy/brique-admin, to run with stubs.
func identityActivate(t *testing.T) string {
	t.Helper()
	raw, err := deploy.Files.ReadFile("brique-admin")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	start := strings.Index(text, "\nidentity_activate() (\n")
	end := strings.Index(text[start:], "\n)\n")
	if start < 0 || end < 0 {
		t.Fatal("brique-admin has no identity_activate")
	}
	return text[start+1 : start+end+3]
}

// A key activation stopped after the key was installed, before its pin was recorded, is finished by running the
// procedure again: the key cannot be activated twice, but the latest generation signs with it, so the pin is recorded
// and the instance started (review A1-02). Another installed key is not taken for it.
func TestAStoppedKeyActivationIsFinishedByRunningItAgain(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	key := "bk1_" + strings.Repeat("n", 43)
	run := func(activate, installed string) (string, error) {
		directory := t.TempDir()
		script := `set -eu
require_no_transition() { :; }
snapshot_selection() { was_running=running; }
cold_stop() { :; }
lifecycle() { echo "start" >> "$BRIQUE_DEPLOY_DIR/calls"; }
host_launcher() { echo "$*" >> "$BRIQUE_DEPLOY_DIR/calls"; }
security() {
    case "$3" in
        activate) exit_code=` + activate + `; return "$exit_code" ;;
        status) printf '{"installed_generation":"g000002","installed_key":{"id":"%s","public_key":"x"},"retained":[],"managed":true}\n' "` + installed + `" ;;
    esac
}
` + identityActivate(t) + `
identity_activate "$1"
`
		command := exec.Command("sh", "-c", script, "sh", key)
		command.Env = append(os.Environ(), "BRIQUE_DEPLOY_DIR="+directory)
		output, err := command.CombinedOutput()
		calls, _ := os.ReadFile(filepath.Join(directory, "calls"))
		if err != nil {
			return string(calls), fmt.Errorf("%v: %s", err, output)
		}
		return string(calls), nil
	}
	pin := "set-fingerprint "
	if calls, err := run("1", key); err != nil || !strings.Contains(calls, pin) || !strings.Contains(calls, "start") {
		t.Fatalf("resuming a stopped activation: %v, calls %q; want the pin recorded and a start", err, calls)
	}
	if calls, err := run("1", "bk1_"+strings.Repeat("o", 43)); err == nil || strings.Contains(calls, pin) {
		t.Fatalf("a failed activation with another installed key recorded a pin: %v, calls %q", err, calls)
	}
	if calls, err := run("0", key); err != nil || !strings.Contains(calls, pin) {
		t.Fatalf("an activation: %v, calls %q", err, calls)
	}
}
