/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package reflexive

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"brique_engine/engine/configuration"
	"brique_engine/engine/shared"
)

// projectionSelection is local to one indexing operation. An excluded
// ancestor excludes its entire subtree, independently of runtime state.
type projectionSelection struct {
	root     string
	excluded map[string]string
}

func newProjectionSelection(root string) *projectionSelection {
	return &projectionSelection{root: root, excluded: map[string]string{}}
}

// excludedAncestor returns the first disabled Context, or an empty string.
// Missing descriptors do not erase historical vocabulary merely because a
// Context has been deleted. Existing ancestors are always checked first.
func (s *projectionSelection) excludedAncestor(ctxID string) (string, error) {
	if excluded, ok := s.excluded[ctxID]; ok {
		return excluded, nil
	}
	dir := s.root
	if ctxID != shared.RootContextID {
		rel, ok := strings.CutPrefix(ctxID, shared.RootContextID+"/")
		if !ok || rel == "" || !filepath.IsLocal(filepath.FromSlash(rel)) || filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel))) != rel {
			return "", fmt.Errorf("invalid Context identity %q", ctxID)
		}
		ancestor, err := s.excludedAncestor(parentCtxOf(ctxID))
		if err != nil {
			return "", err
		}
		if ancestor != "" {
			s.excluded[ctxID] = ancestor
			return ancestor, nil
		}
		dir = filepath.Join(dir, filepath.FromSlash(rel))
	}
	path := filepath.Join(dir, ContextDescriptorFilename)
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		s.excluded[ctxID] = ""
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var descriptor struct {
		Brique map[string]any `json:"brique"`
	}
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	enabled, err := configuration.ContextProjectionEnabled(descriptor.Brique)
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	excluded := ""
	if !enabled {
		excluded = ctxID
	}
	s.excluded[ctxID] = excluded
	return excluded, nil
}

// dropProjectionSubtree removes meaning rows and the directory fingerprints
// that would otherwise prevent a subsequent enabling from reindexing them.
func dropProjectionSubtree(exec sqlExec, ctxID string) (int, error) {
	lo, hi := ctxID+"/", ctxID+"0"
	result, err := exec.Exec(`DELETE FROM elements WHERE ctx_id=? OR (ctx_id>=? AND ctx_id<?)`, ctxID, lo, hi)
	if err != nil {
		return 0, err
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	_, err = exec.Exec(`DELETE FROM scan_dirs WHERE ctx_id=? OR (ctx_id>=? AND ctx_id<?)`, ctxID, lo, hi)
	return int(removed), err
}
