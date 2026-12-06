/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"time"

	"brique_engine/platform/filesystem"
	"brique_engine/platform/protectedfile"
)

func RecordAdministration(directory, action, step string) error {
	switch action {
	case "backup", "restore", "runtime-switch", "runtime-recover", "git-pull", "git-push", "git-recover":
	default:
		return errors.New("unknown administrative action")
	}
	switch step {
	case "begin", "stopped", "checkpointed", "selected", "ready", "complete", "failed":
	default:
		return errors.New("unknown administrative step")
	}
	store := filepath.Join(directory, "launcher")
	if err := protectedfile.ValidateProtectedDirectory(store, nil); err != nil {
		return err
	}
	file, err := protectedfile.OpenProtectedFile(filepath.Join(store, "administration.jsonl"), true, nil, nil)
	if err != nil {
		return err
	}
	defer file.Close()
	locked, err := protectedfile.LockFile(file, true)
	if err != nil || !locked {
		return errors.New("administrative log lock is unavailable")
	}
	defer protectedfile.UnlockFile(file)
	if _, err := file.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	event := struct {
		At     time.Time `json:"at"`
		Action string    `json:"action"`
		Step   string    `json:"step"`
	}{time.Now().UTC(), action, step}
	if err := json.NewEncoder(file).Encode(event); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	filesystem.SyncDir(store)
	return nil
}
