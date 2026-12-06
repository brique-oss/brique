/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package matter

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

var ErrOfflineMatterConflict = errors.New("the Matter changed since it was opened")

// OfflineJSON opens or replaces a small JSON substance. The caller must hold
// the engine's root directory lock for the entire call.
func OfflineJSON(contextDir, id string, replacement []byte, expectedRevision int64) ([]byte, int64, error) {
	if err := validateTransactionBase(id); err != nil {
		return nil, 0, err
	}
	const limit = 64 << 10
	matterDir := filepath.Join(contextDir, "matter")
	for _, dir := range []string{contextDir, matterDir} {
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			return nil, 0, errors.New("the Matter directory is unavailable")
		}
	}
	descriptor := id + matterDescriptorSuffix
	substance := id + ".json"
	if pending, err := pendingMatterTransaction(matterDir, id); err != nil || pending {
		return nil, 0, errors.New("the Matter needs transaction recovery at engine startup")
	}
	read := func(name string) ([]byte, error) {
		path := filepath.Join(matterDir, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
			return nil, fmt.Errorf("unavailable Matter file %s", name)
		}
		return os.ReadFile(path)
	}
	raw, err := read(descriptor)
	if err != nil {
		return nil, 0, err
	}
	var doc map[string]any
	if err := shared.DecodeJSONUseNumber(raw, &doc); err != nil {
		return nil, 0, errors.New("invalid Matter descriptor")
	}
	brique, _ := doc[circulation.KeyBrique].(map[string]any)
	functional, _ := doc[circulation.KeyFunctional].(map[string]any)
	framing, err := matterSubstanceFraming(doc)
	revision := shared.AnyToInt64(brique[circulation.KeyRevision])
	if err != nil || brique[circulation.KeySubstanceMode] != circulation.ValueModeBrique ||
		brique[circulation.KeySubstanceType] != "text" || functional["format"] != "json" ||
		framing != circulation.ValueFramingBytes || revision <= 0 {
		return nil, 0, errors.New("unsupported Matter descriptor for offline editing")
	}
	content, err := read(substance)
	if err != nil || replacement == nil {
		return content, revision, err
	}
	if revision != expectedRevision {
		return nil, 0, ErrOfflineMatterConflict
	}
	if len(replacement) > limit || !json.Valid(replacement) {
		return nil, 0, errors.New("invalid JSON substance")
	}
	next, err := nextRevision(revision)
	if err != nil {
		return nil, 0, err
	}
	state, err := stateForPayload(replacement, framing)
	if err != nil {
		return nil, 0, err
	}
	setMatterSubstanceState(doc, state)
	setBriqueRev(doc, next)
	raw, err = json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, 0, err
	}
	var steps []matterTransactionStep
	defer func() {
		// Once the journal is published, staging files belong to recovery.
		if pending, err := pendingMatterTransaction(matterDir, id); err == nil && !pending {
			for _, step := range steps {
				_ = os.Remove(filepath.Join(matterDir, step.Temporary))
			}
		}
	}()
	for _, entry := range []struct {
		name string
		data []byte
	}{{substance, replacement}, {descriptor, raw}} {
		file, err := os.CreateTemp(matterDir, "."+id+"-*")
		if err != nil {
			return nil, 0, err
		}
		steps = append(steps, matterTransactionStep{Temporary: filepath.Base(file.Name()), Final: entry.name})
		_, writeErr := file.Write(entry.data)
		if writeErr == nil {
			writeErr = file.Sync()
		}
		if err := errors.Join(writeErr, file.Close()); err != nil {
			return nil, 0, err
		}
	}
	// The engine's transaction writer stages the journal by a fixed name.
	if _, err := os.Lstat(matterTransactionPath(matterDir, id) + tmpSuffix); !os.IsNotExist(err) {
		return nil, 0, errors.New("a staged Matter transaction already exists")
	}
	if err := commitMatterTransaction(matterDir, id, circulation.ValueOpWrite, steps); err != nil {
		return nil, 0, err
	}
	return replacement, next, nil
}
