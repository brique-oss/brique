/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package secadmin

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"brique_engine/platform/filesystem"
)

// An applied generation is flushed with its folder: a crash cannot bring back the previous one under an engine that
// already adopted it (review A1-07). A folder that cannot be flushed makes apply fail.
func TestAnAppliedGenerationIsFlushedToDisk(t *testing.T) {
	for _, mode := range []string{"machine", "instance"} {
		t.Run(mode, func(t *testing.T) {
			var d *Dir
			generations := ""
			if mode == "machine" {
				d = initSolo(t)
				generations = filepath.Join(d.Root, GenerationsDir)
			} else {
				d, _ = initSplit(t)
				generations = filepath.Join(d.PolicyRoot, GenerationsDir)
			}
			var flushed []string
			syncGenerationDirectory = func(directory string) error { flushed = append(flushed, directory); return nil }
			t.Cleanup(func() { syncGenerationDirectory = filesystem.SyncDirectory })
			public, _ := newPublicKey(t)
			if err := d.PrincipalAdd("partner", "instance", public); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Apply(ApplyOptions{}); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(flushed, generations) || !slices.Contains(flushed, filepath.Dir(generations)) {
				t.Fatalf("flushed %v, want %s and its parent", flushed, generations)
			}

			syncGenerationDirectory = func(string) error { return errors.New("flush refused") }
			second, _ := newPublicKey(t)
			if err := d.PrincipalAdd("other", "instance", second); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Apply(ApplyOptions{}); err == nil || !strings.Contains(err.Error(), "could not be flushed") {
				t.Fatalf("apply over an unflushable folder = %v", err)
			}
		})
	}
}

// A generation is pruned out of the list with one rename before it is deleted, and what a
// crash left half deleted is removed by the next pruning: a crash never leaves a listed
// generation with missing files.
func TestPruningNeverLeavesAHalfDeletedGenerationListed(t *testing.T) {
	d := initSolo(t)
	m := startEngine(t, d, "g000001")
	left := filepath.Join(d.Root, "staging", prunedPrefix+"g000000")
	if err := os.MkdirAll(left, 0o700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < KeptGenerations+3; i++ {
		public, _ := newPublicKey(t)
		if err := d.PrincipalAdd("p"+strconv.Itoa(i), "instance", public); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Apply(ApplyOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := m.Reload(offlineCatalog()); err != nil {
			t.Fatal(err)
		}
		if _, err := d.PruneGenerations(); err != nil {
			t.Fatal(err)
		}
	}
	if entries, err := os.ReadDir(filepath.Join(d.Root, GenerationsDir)); err != nil || len(entries) > KeptGenerations {
		t.Fatalf("%d generations remain (%v): nothing was pruned", len(entries), err)
	}
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Fatalf("a generation left half deleted by a crash is still there: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(d.Root, "staging"))
	for _, entry := range entries {
		t.Fatalf("staging keeps %s after pruning", entry.Name())
	}
	if _, err := d.Generations(); err != nil {
		t.Fatalf("the generations do not verify after pruning: %v", err)
	}
}
