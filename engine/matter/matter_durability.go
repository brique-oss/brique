/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package matter

import (
	"path/filepath"
	"sync/atomic"

	"brique_engine/platform/filesystem"
)

// Every Matter write is atomic: it is staged under a temporary name, then renamed over its final name, and a
// multi-file commit is journaled so that it rolls forward after an interruption. By default nothing is flushed to the
// disk (review decision C): a process that stops, even killed, loses nothing, but a power cut or a kernel crash can
// lose the last writes, or bring a Matter back to its previous content. With durable_writes (root context.json,
// matter block) every staged file is flushed before it is renamed and its folder after, so a write that answered ok
// survives a power cut, at the price of a few disk flushes per write.
var durableWrites atomic.Bool

var (
	syncMatterFile      = filesystem.SyncFile
	syncMatterDirectory = filesystem.SyncDirectory
)

func setDurableWrites(on bool) { durableWrites.Store(on) }

// flushMatterFile flushes a staged file when durable writes are on.
func flushMatterFile(path string) error {
	if !durableWrites.Load() {
		return nil
	}
	return syncMatterFile(path)
}

// publishMatterFile renames a staged file over its final name. With durable writes the staged content is flushed
// first and the folder after.
func publishMatterFile(temporary, final string) error {
	if err := flushMatterFile(temporary); err != nil {
		return err
	}
	if err := filesystem.AtomicReplace(temporary, final); err != nil {
		return err
	}
	if !durableWrites.Load() {
		return nil
	}
	return syncMatterDirectory(filepath.Dir(final))
}
