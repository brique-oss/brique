//go:build unix

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"os"
	"path/filepath"
	"testing"
)

// restoreAdministration is the administration of a deployment that restores a backup: its ./admin, deploy/ recipes
// and host/brique-launcher.
func restoreAdministration(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"admin":                "#!/bin/sh\n# admin of the restoring deployment\n",
		"deploy/brique-admin":  "#!/bin/sh\n# recipes\n",
		"deploy/compose.yaml":  "name: test\n",
		"host/brique-launcher": "#!/bin/sh\n# host launcher\n",
	} {
		path := filepath.Join(directory, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o700)
		if filepath.Ext(name) == ".yaml" {
			mode = 0o600
		}
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

// A restored deployment is administered from its own directory: the restore installs the ./admin, deploy/ and
// host/brique-launcher of the deployment that restores it, with their permissions. Before, the restored directory
// held only the state, and could be driven only by another deployment's ./admin through BRIQUE_DEPLOY_DIR.
func TestARestoredDeploymentGetsTheAdministrationOfTheRestoringOne(t *testing.T) {
	fixture := setupColdTestDeployment(t)
	backup := fixture.backup(t)
	checkpoint, err := testDeploymentMaintenance.TakeColdCheckpoint(fixture.directory)
	if err != nil {
		t.Fatal(err)
	}
	checkpointFile := filepath.Join(fixture.directory, "checkpoint.json")
	writeColdTestJSON(t, checkpointFile, checkpoint)
	runtimeFile := filepath.Join(fixture.runtimeDirectory, RuntimeManifestName)
	administration := restoreAdministration(t)

	target := filepath.Join(fixture.directory, "restored")
	if err := testDeploymentMaintenance.RestoreColdBackup(backup, target, runtimeFile, fixture.image, checkpointFile, administration); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"admin", "deploy/brique-admin", "deploy/compose.yaml", "host/brique-launcher"} {
		want, err := os.ReadFile(filepath.Join(administration, name))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(target, name))
		if err != nil || string(got) != string(want) {
			t.Fatalf("restored %s = %q, %v; want the restoring deployment's", name, got, err)
		}
		source, _ := os.Stat(filepath.Join(administration, name))
		restored, _ := os.Stat(filepath.Join(target, name))
		if restored.Mode().Perm() != source.Mode().Perm() {
			t.Fatalf("restored %s has mode %v, want %v", name, restored.Mode().Perm(), source.Mode().Perm())
		}
	}

	// An incomplete or linked administration is refused, and nothing appears at the destination.
	refused := func(name string, change func(directory string)) {
		t.Helper()
		directory := restoreAdministration(t)
		change(directory)
		destination := filepath.Join(fixture.directory, "refused-"+name)
		if err := testDeploymentMaintenance.RestoreColdBackup(backup, destination, runtimeFile, fixture.image, checkpointFile, directory); err == nil {
			t.Fatalf("%s: restore accepted the administration", name)
		}
		if _, err := os.Lstat(destination); !os.IsNotExist(err) {
			t.Fatalf("%s: a refused restore left %s: %v", name, destination, err)
		}
	}
	refused("no-host-launcher", func(directory string) {
		if err := os.Remove(filepath.Join(directory, "host", "brique-launcher")); err != nil {
			t.Fatal(err)
		}
	})
	refused("linked-admin", func(directory string) {
		admin := filepath.Join(directory, "admin")
		if err := os.Remove(admin); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("/bin/sh", admin); err != nil {
			t.Fatal(err)
		}
	})
	if err := testDeploymentMaintenance.RestoreColdBackup(backup, filepath.Join(fixture.directory, "refused-relative-path"), runtimeFile, fixture.image, checkpointFile, "relative/administration"); err == nil {
		t.Fatal("restore accepted a relative administration directory")
	}
}
