/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"brique_engine/engine/security/hostdir"
	"brique_engine/platform/filesystem"
	"brique_engine/platform/locking"
)

// A new instance is created under a mark: <launcher data>/creations/<name>/, locked while the creation runs, whose
// record names what the creation made (the instance folder, then its BriqueSec directory). A failed creation removes
// both itself; a creation cut short (the Launcher killed, or stopped past its budget) leaves the mark unlocked, and the
// next Launcher start removes what it names, so the name can be used again (review A1-05, X1-06).
const (
	creationsDirectory = "creations"
	creationRecordFile = "record.json"
)

type creationRecord struct {
	Alias   string `json:"alias"`
	Target  string `json:"target,omitempty"`  // the instance folder this creation made
	Machine string `json:"machine,omitempty"` // the BriqueSec directory this creation reserved
}

type creationMark struct {
	directory string
	lock      locking.DirectoryLock
	record    creationRecord
}

func (s Store) creationsPath() (string, error) {
	directory, err := filepath.Abs(s.Directory)
	if err != nil || s.Directory == "" {
		return "", errors.New("invalid launcher data directory")
	}
	return filepath.Join(directory, creationsDirectory), nil
}

// beginCreation marks the creation of alias. A mark left by an interrupted creation of the same name is recovered
// first; a creation of that name still running elsewhere is refused.
func (s Store) beginCreation(alias string) (*creationMark, error) {
	parent, err := s.creationsPath()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, fmt.Errorf("prepare the creation journal: %w", err)
	}
	directory := filepath.Join(parent, alias)
	if err := os.Mkdir(directory, 0o700); errors.Is(err, fs.ErrExist) {
		if err := s.recoverCreation(directory); err != nil {
			return nil, err
		}
		err = os.Mkdir(directory, 0o700)
		if err != nil {
			return nil, fmt.Errorf("mark the creation: %w", err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("mark the creation: %w", err)
	}
	lock, err := locking.AcquireDirectoryLock(directory)
	if err != nil {
		_ = os.RemoveAll(directory)
		if errors.Is(err, locking.ErrDirectoryLocked) {
			return nil, fmt.Errorf("a creation of %q is already running", alias)
		}
		return nil, fmt.Errorf("lock the creation mark: %w", err)
	}
	mark := &creationMark{directory: directory, lock: lock, record: creationRecord{Alias: alias}}
	if err := mark.save(); err != nil {
		mark.finish()
		return nil, err
	}
	return mark, nil
}

func (m *creationMark) save() error {
	raw, err := json.Marshal(m.record)
	if err != nil {
		return err
	}
	if err := filesystem.WriteFileAtomic(filepath.Join(m.directory, creationRecordFile), raw, 0o600); err != nil {
		return fmt.Errorf("record the creation: %w", err)
	}
	return nil
}

func (m *creationMark) noteTarget(target string) error {
	m.record.Target = target
	return m.save()
}

func (m *creationMark) noteMachine(machine string) error {
	m.record.Machine = machine
	return m.save()
}

// abandon removes what the creation made, then the mark.
func (m *creationMark) abandon() {
	removeCreated(m.record)
	m.finish()
}

// finish removes the mark: the creation is registered, or abandoned.
func (m *creationMark) finish() {
	_ = m.lock.Close()
	_ = os.RemoveAll(m.directory)
}

func removeCreated(record creationRecord) {
	if record.Target != "" {
		_ = os.RemoveAll(record.Target)
	}
	if record.Machine != "" {
		_ = os.RemoveAll(record.Machine)
	}
}

// RecoverInterruptedCreations removes what interrupted creations left: their instance folder and BriqueSec directory,
// unless a registered instance uses them. A creation still running (its mark is locked) is left alone. It returns the
// names it recovered.
func (s Store) RecoverInterruptedCreations() ([]string, error) {
	parent, err := s.creationsPath()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(parent)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var recovered []string
	var failures []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		switch err := s.recoverCreation(filepath.Join(parent, entry.Name())); {
		case err == nil:
			recovered = append(recovered, entry.Name())
		case !errors.Is(err, errCreationRunning):
			failures = append(failures, fmt.Sprintf("%s: %v", entry.Name(), err))
		}
	}
	if len(failures) > 0 {
		return recovered, fmt.Errorf("recover interrupted creations: %s", strings.Join(failures, "; "))
	}
	return recovered, nil
}

var errCreationRunning = errors.New("a creation of this name is already running")

func (s Store) recoverCreation(directory string) error {
	lock, err := locking.AcquireDirectoryLock(directory)
	if errors.Is(err, locking.ErrDirectoryLocked) {
		return fmt.Errorf("%w: %s", errCreationRunning, filepath.Base(directory))
	} else if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	var record creationRecord
	if raw, err := os.ReadFile(filepath.Join(directory, creationRecordFile)); err == nil {
		if err := json.Unmarshal(raw, &record); err != nil {
			return fmt.Errorf("read the creation record: %w", err)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	registry, err := s.List()
	if err != nil {
		return err
	}
	// What a registered instance uses is never removed: the creation got as far as registration, or the name was
	// reused since.
	for _, instance := range registry.Instances {
		if record.Target != "" && within(record.Target, instance.RootPath) {
			record.Target = ""
		}
		if id, err := hostdir.InstanceID(instance.RootPath); err == nil && record.Machine != "" {
			if machine, err := hostdir.Default(id); err == nil && canonicalPath(machine) == canonicalPath(record.Machine) {
				record.Machine = ""
			}
		}
	}
	// Only a default BriqueSec directory is ever reserved by a creation.
	if record.Machine != "" {
		if expected, err := hostdir.Default(filepath.Base(record.Machine)); err != nil || filepath.Clean(expected) != filepath.Clean(record.Machine) {
			record.Machine = ""
		}
	}
	removeCreated(record)
	_ = lock.Close()
	return os.RemoveAll(directory)
}

// within says whether path is directory or inside it, links resolved.
func within(directory, path string) bool {
	relative, err := filepath.Rel(canonicalPath(directory), canonicalPath(path))
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(filepath.Separator))
}

func canonicalPath(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return filepath.Clean(path)
}
