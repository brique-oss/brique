/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"brique_engine/platform/locking"
)

// renumberRegisteredRoot rewrites the registry as if the volume holding the root had another number, the way macOS
// renumbers volumes across a restart, and returns the volume number it wrote.
func renumberRegisteredRoot(t *testing.T, store Store, file string) string {
	t.Helper()
	path := filepath.Join(store.Directory, filepath.FromSlash(registryRelative))
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var registry Registry
	if err := json.Unmarshal(content, &registry); err != nil {
		t.Fatal(err)
	}
	volume := "1"
	if registry.Instances[0].RootObject.Volume == volume {
		volume = "2"
	}
	registry.Instances[0].RootObject.Volume = volume
	if file != "" {
		registry.Instances[0].RootObject.File = file
	}
	if content, err = json.MarshalIndent(registry, "", "  "); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	return volume
}

func TestARenumberedVolumeKeepsTheInstanceUsable(t *testing.T) {
	t.Run("same directory on a renumbered volume is followed", func(t *testing.T) {
		store, root, engine := testStore(t)
		if _, err := store.Add(context.Background(), AddOptions{Alias: "alpha", RootPath: root, EnginePath: engine}); err != nil {
			t.Fatal(err)
		}
		before, err := store.List()
		if err != nil {
			t.Fatal(err)
		}
		renumberRegisteredRoot(t, store, "")
		instance, err := store.Get("alpha")
		if err != nil {
			t.Fatal(err)
		}
		current, err := locking.DirectoryObjectIdentity(root)
		if err != nil {
			t.Fatal(err)
		}
		if instance.RootObject.Key() != current.Key() {
			t.Fatalf("root object %v, want the current %v", instance.RootObject, current)
		}
		if err := verifyRegisteredObjects(instance); err != nil {
			t.Fatalf("the instance stays refused: %v", err)
		}
		after, err := store.List()
		if err != nil {
			t.Fatal(err)
		}
		if after.Revision != before.Revision+1 {
			t.Fatalf("revision %d after re-anchoring, want %d", after.Revision, before.Revision+1)
		}
	})

	t.Run("a directory replaced at its path stays refused", func(t *testing.T) {
		store, root, engine := testStore(t)
		if _, err := store.Add(context.Background(), AddOptions{Alias: "alpha", RootPath: root, EnginePath: engine}); err != nil {
			t.Fatal(err)
		}
		// Keep the old directory alive so the new one cannot reuse its file number.
		if err := os.Rename(root, root+".old"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
		volume := renumberRegisteredRoot(t, store, "")
		instance, err := store.Get("alpha")
		if err != nil {
			t.Fatal(err)
		}
		if instance.RootObject.Volume != volume {
			t.Fatalf("a replaced directory was re-anchored: %v", instance.RootObject)
		}
		if err := verifyRegisteredObjects(instance); err == nil {
			t.Fatal("a replaced directory is accepted")
		}
	})

	t.Run("another file number is not followed", func(t *testing.T) {
		store, root, engine := testStore(t)
		if _, err := store.Add(context.Background(), AddOptions{Alias: "alpha", RootPath: root, EnginePath: engine}); err != nil {
			t.Fatal(err)
		}
		volume := renumberRegisteredRoot(t, store, "abc")
		instance, err := store.Get("alpha")
		if err != nil {
			t.Fatal(err)
		}
		if instance.RootObject.Volume != volume || instance.RootObject.File != "abc" {
			t.Fatalf("an identity with another file number was re-anchored: %v", instance.RootObject)
		}
		if err := verifyRegisteredObjects(instance); err == nil {
			t.Fatal("an identity with another file number is accepted")
		}
	})
}
