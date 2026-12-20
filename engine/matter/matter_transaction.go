/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 */

package matter

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"brique_engine/engine/circulation"
)

const matterTransactionSuffix = ".matter-txn.json"

type matterTransactionStep struct {
	Temporary string `json:"temporary"`
	Final     string `json:"final"`
}

type matterTransaction struct {
	Version  int                     `json:"version"`
	MatterID string                  `json:"matter_id"`
	Op       string                  `json:"op"`
	Steps    []matterTransactionStep `json:"steps"`
	Append   *matterAppendStep       `json:"append,omitempty"`
	Deletes  []string                `json:"deletes,omitempty"`
}

type matterAppendStep struct {
	Block       string `json:"block"`
	Payload     string `json:"payload"`
	BaseBytes   int64  `json:"base_bytes"`
	AppendBytes int64  `json:"append_bytes"`
}

func matterTransactionPath(root, matterID string) string {
	return filepath.Join(root, "."+matterID+matterTransactionSuffix)
}

func pendingMatterTransaction(root, matterID string) (bool, error) {
	_, err := os.Stat(matterTransactionPath(root, matterID))
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}

func validateTransactionBase(name string) error {
	if strings.TrimSpace(name) == "" || filepath.Base(name) != name || name == "." || name == ".." {
		return fmt.Errorf("invalid transaction filename %q", name)
	}
	return nil
}

// commitMatterTransaction records enough information to roll a multi-file
// Matter commit forward after a process interruption. Every step must already
// have been fully staged in the Matter directory.
func commitMatterTransaction(root, matterID, op string, steps []matterTransactionStep) error {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(matterID) == "" || len(steps) == 0 {
		return fmt.Errorf("invalid matter transaction")
	}
	for _, step := range steps {
		if err := validateTransactionBase(step.Temporary); err != nil {
			return err
		}
		if err := validateTransactionBase(step.Final); err != nil {
			return err
		}
	}
	if pending, err := pendingMatterTransaction(root, matterID); err != nil {
		return err
	} else if pending {
		return fmt.Errorf("matter %s has a recovery-pending transaction", matterID)
	}
	// With durable writes, what the journal names is on disk before the journal is: a recovery never rolls
	// forward a staged file that a power cut emptied.
	for _, step := range steps {
		if err := flushMatterFile(filepath.Join(root, step.Temporary)); err != nil {
			return err
		}
	}
	record := matterTransaction{Version: 1, MatterID: matterID, Op: op, Steps: steps}
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	journal := matterTransactionPath(root, matterID)
	journalTmp := journal + tmpSuffix
	if err := os.WriteFile(journalTmp, encoded, 0o600); err != nil {
		return err
	}
	if err := publishMatterFile(journalTmp, journal); err != nil {
		return err
	}
	for _, step := range steps {
		if err := publishMatterFile(filepath.Join(root, step.Temporary), filepath.Join(root, step.Final)); err != nil {
			return err
		}
	}
	if err := os.Remove(journal); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func recoverMatterTransactions(root string) error {
	failed, err := recoverMatterTransactionsEach(root)
	if err != nil {
		return err
	}
	for _, failure := range failed {
		return failure
	}
	return nil
}

// recoverMatterTransactionsEach completes or rolls back the transaction journal of each Matter. A journal it cannot
// recover is left in place, as evidence, and reported by Matter id: only that Matter is quarantined (D-02). The error
// is for the directory itself.
func recoverMatterTransactionsEach(root string) (map[string]error, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	failed := map[string]error{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), matterTransactionSuffix) {
			continue
		}
		if err := recoverMatterTransaction(root, entry.Name()); err != nil {
			failed[strings.TrimSuffix(strings.TrimPrefix(entry.Name(), "."), matterTransactionSuffix)] = err
		}
	}
	return failed, nil
}

// offlineTemporary is the name os.CreateTemp gives an offline write (matter_offline.go: "."+id+"-*").
var offlineTemporary = regexp.MustCompile(`^\..+-[0-9]+$`)

// removeMatterTemporaries removes, at start and after the journals were recovered, the temporaries an interrupted
// engine left in matter/ (X1-06): lease and write temporaries (*.tmp, journals being written included), append blocks
// and offline writes. Only the names the Matter code produces are touched, and none of a quarantined Matter, whose
// journal may still name them. It returns how many were removed.
func removeMatterTemporaries(root string, quarantined map[string]string) int {
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() {
			continue
		}
		// Append blocks and offline writes are hidden names; a visible name is only ever a .tmp write or lease file.
		hidden := strings.HasPrefix(name, ".")
		if !strings.HasSuffix(name, tmpSuffix) && !(hidden && (strings.HasSuffix(name, ".append.block") || offlineTemporary.MatchString(name))) {
			continue
		}
		owned := false
		for matterID := range quarantined {
			if strings.HasPrefix(name, matterID+".") || strings.HasPrefix(name, "."+matterID+".") || strings.HasPrefix(name, "."+matterID+"-") {
				owned = true
				break
			}
		}
		if owned || isLiveSubstance(root, name) {
			continue
		}
		if os.Remove(filepath.Join(root, name)) == nil {
			removed++
		}
	}
	return removed
}

// isLiveSubstance tells whether a visible name ending in .tmp is the substance of a Matter whose format is "tmp": an
// element name may hold dots, so <id>.tmp is a real file when <id>.matter.json says so. A hidden name (a leading
// dot) is never a Matter file: element names start with a letter or a digit.
func isLiveSubstance(root, name string) bool {
	if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, tmpSuffix) {
		return false
	}
	descriptor, err := readJSONMapFile(filepath.Join(root, strings.TrimSuffix(name, tmpSuffix)+matterDescriptorSuffix))
	if err != nil {
		// A descriptor that exists but cannot be read keeps the file: removing it is never a guess.
		_, statErr := os.Stat(filepath.Join(root, strings.TrimSuffix(name, tmpSuffix)+matterDescriptorSuffix))
		return !os.IsNotExist(statErr)
	}
	functional, _ := descriptor[circulation.KeyFunctional].(map[string]any)
	return extensionFromFunctional(functional) == strings.TrimPrefix(tmpSuffix, ".")
}

func recoverMatterTransaction(root, name string) error {
	journal := filepath.Join(root, name)
	encoded, err := os.ReadFile(journal)
	if err != nil {
		return err
	}
	var record matterTransaction
	if err := json.Unmarshal(encoded, &record); err != nil {
		return fmt.Errorf("decode %s: %w", name, err)
	}
	if record.Version != 1 || strings.TrimSpace(record.MatterID) == "" || (len(record.Steps) == 0 && record.Append == nil && len(record.Deletes) == 0) {
		return fmt.Errorf("invalid matter transaction %s", name)
	}
	if record.Append != nil {
		if err := applyAppendTransaction(root, record.Append); err != nil {
			return fmt.Errorf("recover append %s: %w", name, err)
		}
	}
	for _, step := range record.Steps {
		if err := validateTransactionBase(step.Temporary); err != nil {
			return err
		}
		if err := validateTransactionBase(step.Final); err != nil {
			return err
		}
		temporary := filepath.Join(root, step.Temporary)
		final := filepath.Join(root, step.Final)
		if _, err := os.Stat(temporary); err == nil {
			if err := publishMatterFile(temporary, final); err != nil {
				return err
			}
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		if _, err := os.Stat(final); err != nil {
			return fmt.Errorf("transaction %s lost both %s and %s", name, step.Temporary, step.Final)
		}
	}
	for _, name := range record.Deletes {
		if err := validateTransactionBase(name); err != nil {
			return err
		}
		if err := os.Remove(filepath.Join(root, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if record.Append != nil {
		_ = os.Remove(filepath.Join(root, record.Append.Block))
	}
	if err := os.Remove(journal); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func commitMatterDeleteTransaction(root, matterID string, names []string) error {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(matterID) == "" || len(names) == 0 {
		return fmt.Errorf("invalid matter delete transaction")
	}
	for _, name := range names {
		if err := validateTransactionBase(name); err != nil {
			return err
		}
	}
	record := matterTransaction{Version: 1, MatterID: matterID, Op: "delete", Deletes: names}
	if err := writeMatterTransactionRecord(root, record); err != nil {
		return err
	}
	for _, name := range names {
		if err := os.Remove(filepath.Join(root, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.Remove(matterTransactionPath(root, matterID))
}

func writeMatterTransactionRecord(root string, record matterTransaction) error {
	if pending, err := pendingMatterTransaction(root, record.MatterID); err != nil {
		return err
	} else if pending {
		return fmt.Errorf("matter %s has a recovery-pending transaction", record.MatterID)
	}
	encoded, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	journal := matterTransactionPath(root, record.MatterID)
	journalTmp := journal + tmpSuffix
	if err := os.WriteFile(journalTmp, encoded, 0o600); err != nil {
		return err
	}
	return publishMatterFile(journalTmp, journal)
}

func applyAppendTransaction(root string, appendStep *matterAppendStep) error {
	if appendStep == nil || appendStep.BaseBytes < 0 || appendStep.AppendBytes < 0 {
		return fmt.Errorf("invalid append transaction")
	}
	if err := validateTransactionBase(appendStep.Block); err != nil {
		return err
	}
	if err := validateTransactionBase(appendStep.Payload); err != nil {
		return err
	}
	payloadPath := filepath.Join(root, appendStep.Payload)
	blockPath := filepath.Join(root, appendStep.Block)
	info, err := os.Stat(payloadPath)
	if err != nil {
		return err
	}
	expectedFinal := appendStep.BaseBytes + appendStep.AppendBytes
	currentSize := info.Size()
	if currentSize == expectedFinal {
		return nil
	}
	if currentSize >= appendStep.BaseBytes && currentSize < expectedFinal {
		blockInfo, err := os.Stat(blockPath)
		if err != nil {
			return err
		}
		if blockInfo.Size() != appendStep.AppendBytes {
			return fmt.Errorf("append block size mismatch")
		}
		if currentSize != appendStep.BaseBytes {
			if err := os.Truncate(payloadPath, appendStep.BaseBytes); err != nil {
				return err
			}
		}
		block, err := os.Open(blockPath)
		if err != nil {
			return err
		}
		defer block.Close()
		file, err := os.OpenFile(payloadPath, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			return err
		}
		if _, err = io.CopyN(file, block, appendStep.AppendBytes); err == nil {
			err = file.Sync()
		}
		closeErr := file.Close()
		if err != nil {
			return err
		}
		return closeErr
	}
	return fmt.Errorf("payload size %d is outside append recovery bounds [%d,%d]", currentSize, appendStep.BaseBytes, expectedFinal)
}

func commitMatterAppendTransaction(root, matterID string, appendStep matterAppendStep, descriptorStep matterTransactionStep) error {
	if err := validateTransactionBase(descriptorStep.Temporary); err != nil {
		return err
	}
	if err := validateTransactionBase(descriptorStep.Final); err != nil {
		return err
	}
	for _, staged := range []string{appendStep.Block, descriptorStep.Temporary} {
		if err := flushMatterFile(filepath.Join(root, staged)); err != nil {
			return err
		}
	}
	record := matterTransaction{
		Version: 1, MatterID: matterID, Op: "append",
		Append: &appendStep, Steps: []matterTransactionStep{descriptorStep},
	}
	if err := writeMatterTransactionRecord(root, record); err != nil {
		return err
	}
	if err := applyAppendTransaction(root, &appendStep); err != nil {
		return err
	}
	if err := publishMatterFile(filepath.Join(root, descriptorStep.Temporary), filepath.Join(root, descriptorStep.Final)); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(root, appendStep.Block))
	return os.Remove(matterTransactionPath(root, matterID))
}
