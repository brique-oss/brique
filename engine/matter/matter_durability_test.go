/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package matter

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"brique_engine/engine/configuration"
	"brique_engine/platform/filesystem"
)

// recordFlushes replaces the disk flushes of Matter writes by a record of them.
func recordFlushes(t *testing.T) *[]string {
	t.Helper()
	var flushes []string
	syncMatterFile = func(path string) error { flushes = append(flushes, "file "+filepath.Base(path)); return nil }
	syncMatterDirectory = func(string) error { flushes = append(flushes, "folder"); return nil }
	t.Cleanup(func() {
		syncMatterFile, syncMatterDirectory = filesystem.SyncFile, filesystem.SyncDirectory
		setDurableWrites(false)
	})
	return &flushes
}

// durable_writes is read from the root context only, off by default (review decision C).
func TestDurableWritesFollowTheRootSetting(t *testing.T) {
	t.Cleanup(func() { setDurableWrites(false) })
	NewMatterLoopWithConfig(nil, map[string]any{configuration.KeyMatterDurableWrites: true})
	if !durableWrites.Load() {
		t.Fatal("durable_writes true left the writes unflushed")
	}
	NewMatterLoopWithConfig(nil, map[string]any{})
	if durableWrites.Load() {
		t.Fatal("durable writes are on by default")
	}
	setDurableWrites(true)
	NewMatterLoopWithSharedHTTP(nil, map[string]any{configuration.KeyMatterDurableWrites: false}, NewHTTPSubstanceGetter(nil))
	if !durableWrites.Load() {
		t.Fatal("a child context changed the instance setting")
	}
}

func stagedTransaction(t *testing.T) (string, []matterTransactionStep) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "m1.json.tmp"), []byte(`{"v":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, []matterTransactionStep{{Temporary: "m1.json.tmp", Final: "m1.json"}}
}

// With durable writes, what a commit journal names is flushed before the journal, and every rename is followed by a
// flush of its folder: a recovery after a power cut never rolls forward an empty staged file.
func TestADurableCommitFlushesWhatItNamesBeforeItsJournal(t *testing.T) {
	flushes := recordFlushes(t)
	setDurableWrites(true)
	root, steps := stagedTransaction(t)
	if err := commitMatterTransaction(root, "m1", "write", steps); err != nil {
		t.Fatal(err)
	}
	journal := "file " + filepath.Base(matterTransactionPath(root, "m1")) + tmpSuffix
	staged, journalAt := slices.Index(*flushes, "file m1.json.tmp"), slices.Index(*flushes, journal)
	if staged < 0 || journalAt < 0 || staged > journalAt {
		t.Fatalf("flushes %v: the staged file must be flushed before the journal", *flushes)
	}
	if folders := len(slices.DeleteFunc(slices.Clone(*flushes), func(s string) bool { return s != "folder" })); folders < 2 {
		t.Fatalf("flushes %v: the journal and the step renames must each flush the folder", *flushes)
	}
	if raw, err := os.ReadFile(filepath.Join(root, "m1.json")); err != nil || string(raw) != `{"v":2}` {
		t.Fatalf("commit result %q, %v", raw, err)
	}
}

func TestByDefaultAMatterCommitFlushesNothing(t *testing.T) {
	flushes := recordFlushes(t)
	root, steps := stagedTransaction(t)
	if err := commitMatterTransaction(root, "m1", "write", steps); err != nil {
		t.Fatal(err)
	}
	if len(*flushes) != 0 {
		t.Fatalf("flushes without durable_writes: %v", *flushes)
	}
}
