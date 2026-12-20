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

	"brique_engine/engine/security/hostdir"
)

// A creation that fails after BriqueSec wrote its keys removes them with the instance folder: the next try gets the
// same identity, not "<name>-2" next to an orphaned directory (review A1-05).
func TestAFailedCreationRemovesTheSecurityDirectoryItReserved(t *testing.T) {
	store, options, _ := creationFixture(t, "#!/bin/sh\ncase \"$3\" in init) echo key > MACHINE/key ;; principal) echo 'no luck' >&2; exit 3 ;; esac\n")
	machine, err := hostdir.Default(options.Name)
	if err != nil {
		t.Fatal(err)
	}
	script, _ := os.ReadFile(options.SecurityBinary)
	if err := os.WriteFile(options.SecurityBinary, []byte(strings.ReplaceAll(string(script), "MACHINE", machine)), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateInstance(context.Background(), options); err == nil || !strings.Contains(err.Error(), "no luck") {
		t.Fatalf("error: %v", err)
	}
	if _, err := os.Stat(machine); !os.IsNotExist(err) {
		t.Fatalf("the reserved security directory was left behind: %v", err)
	}
	if _, err := os.Stat(filepath.Join(options.ParentDirectory, options.Name)); !os.IsNotExist(err) {
		t.Fatalf("the instance folder was left behind: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(store.Directory, creationsDirectory)); len(entries) != 0 {
		t.Fatalf("the creation mark was left behind: %v", entries)
	}
}

// interruptedCreation leaves a mark as a killed Launcher would: unlocked, naming a folder and a security directory.
func interruptedCreation(t *testing.T, store Store, alias string) (target, machine string) {
	t.Helper()
	mark, err := store.beginCreation(alias)
	if err != nil {
		t.Fatal(err)
	}
	target = filepath.Join(t.TempDir(), alias)
	if machine, err = hostdir.Default(alias); err != nil {
		t.Fatal(err)
	}
	for _, directory := range []string{filepath.Join(target, "root"), machine} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := mark.noteTarget(target); err != nil {
		t.Fatal(err)
	}
	if err := mark.noteMachine(machine); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machine, "key"), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = mark.lock.Close()
	return target, machine
}

func TestTheNextStartRemovesWhatAnInterruptedCreationLeft(t *testing.T) {
	store, options, record := creationFixture(t, "#!/bin/sh\necho \"$@\" >> RECORD\n")
	target, machine := interruptedCreation(t, store, options.Name)
	running, err := store.beginCreation("running")
	if err != nil {
		t.Fatal(err)
	}
	defer running.finish()

	recovered, err := store.RecoverInterruptedCreations()
	if err != nil || len(recovered) != 1 || recovered[0] != options.Name {
		t.Fatalf("recovered %v, %v", recovered, err)
	}
	for _, left := range []string{target, machine, filepath.Join(store.Directory, creationsDirectory, options.Name)} {
		if _, err := os.Stat(left); !os.IsNotExist(err) {
			t.Fatalf("%s was left behind: %v", left, err)
		}
	}
	if _, err := os.Stat(running.directory); err != nil {
		t.Fatalf("a running creation lost its mark: %v", err)
	}
	// The name can be created again, with its own identity.
	if _, err := store.CreateInstance(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(record); !strings.Contains(string(raw), " init --instance demo --solo") {
		t.Fatalf("the new creation did not get its own name back:\n%s", raw)
	}
}

func TestRecoveryKeepsWhatARegisteredInstanceUses(t *testing.T) {
	store, options, _ := creationFixture(t, "#!/bin/sh\nexit 0\n")
	target, machine := interruptedCreation(t, store, options.Name)
	access := filepath.Join(hostdir.PolicyDirectory(filepath.Join(target, "root")), hostdir.AccessFile)
	if err := os.MkdirAll(filepath.Dir(access), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(access, []byte(`{"format":"brique-access-source","version":"1","instance_id":"demo","policy_id":"main","principals":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "root", "context.json"), []byte(`{"brique":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add(context.Background(), AddOptions{Alias: options.Name, RootPath: filepath.Join(target, "root"),
		EnginePath: options.EnginePath, Supervision: SupervisionManaged}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecoverInterruptedCreations(); err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{target, filepath.Join(machine, "key")} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("%s of a registered instance was removed: %v", kept, err)
		}
	}
}
