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
// the engine's root directory lock for the entire call. A replacement follows
// matter.write: the same inline limit, the same journaled commit, and the same
// durable event marker, so a durable subscriber learns of the change when the
// engine next starts (review X7-04).
func OfflineJSON(contextDir, id string, replacement []byte, expectedRevision int64) ([]byte, int64, error) {
	if err := validateTransactionBase(id); err != nil {
		return nil, 0, err
	}
	limit := defaultInlineMaxBytes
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
	if int64(len(replacement)) > limit || !json.Valid(replacement) {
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
	marker, err := stageOfflineMatterEventMarker(matterDir, id, next)
	if err != nil {
		return nil, 0, err
	}
	if err := commitMatterTransaction(matterDir, id, circulation.ValueOpWrite, steps); err != nil {
		if _, journalErr := os.Stat(matterTransactionPath(matterDir, id)); os.IsNotExist(journalErr) && marker != "" {
			_ = os.Remove(marker)
		}
		return nil, 0, err
	}
	return replacement, next, nil
}

// stageOfflineMatterEventMarker writes the marker matter.write would stage for
// the durable subscriptions of the Matter. The engine reconciles it at startup:
// it delivers the event once the revision is committed and drops it otherwise.
func stageOfflineMatterEventMarker(matterDir, id string, revision int64) (string, error) {
	dir := filepath.Join(matterDir, matterEventDirName)
	subscriptions, _, err := readMatterSubscriptions(filepath.Join(dir, "subscriptions.json"))
	if err != nil {
		return "", errors.New("the Matter event subscriptions are unreadable")
	}
	durable := make([]MatterSubscription, 0)
	for _, subscription := range subscriptions {
		if subscription.Durable && subscription.MatterID == id {
			durable = append(durable, subscription)
		}
	}
	if len(durable) == 0 {
		return "", nil
	}
	marker := matterEventMarker{Format: matterEventMarkerFormat, ID: circulation.NewIntentionID(), MatterID: id,
		Revision: revision, Params: matterWrittenEventParams(id, revision, ""), Subscriptions: durable}
	path := filepath.Join(dir, "event-"+marker.ID+".json")
	if err := atomicWriteEventJSON(path, marker); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}
