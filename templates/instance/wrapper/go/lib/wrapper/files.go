/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package wrapper

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

// WriteAtomic replaces path with bytes already serialized by the caller. The file is created readable by its owner only (0600),
// as in every runtime and in the engine; the file and then its directory are synced, so the replacement survives a power cut
// (the directory sync is best effort: some platforms cannot sync a directory).
func WriteAtomic(path string, data []byte) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".brique-write-")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := replaceRetrying(func() error { return os.Rename(file.Name(), path) }, heldOpen, time.Sleep); err != nil {
		return err
	}
	if directory, err := os.Open(filepath.Dir(path)); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}

// replaceDelays are the waits between attempts to replace a file another process holds open. On Windows a file being
// read (by the engine, an editor, an antivirus) cannot be replaced until it is closed: the replacement is retried for
// about two seconds, as the engine and every runtime do.
var replaceDelays = []time.Duration{5, 10, 20, 50, 100, 200, 400, 600, 800}

func replaceRetrying(move func() error, held func(error) bool, sleep func(time.Duration)) error {
	err := move()
	for _, delay := range replaceDelays {
		if err == nil || !held(err) {
			return err
		}
		sleep(delay * time.Millisecond)
		err = move()
	}
	return err
}

// heldOpen reports a Windows replacement refused because the file is open elsewhere (access denied, sharing or lock
// violation). Elsewhere a rename never fails that way.
func heldOpen(err error) bool {
	var code syscall.Errno
	return runtime.GOOS == "windows" && errors.As(err, &code) && (code == 5 || code == 32 || code == 33)
}
