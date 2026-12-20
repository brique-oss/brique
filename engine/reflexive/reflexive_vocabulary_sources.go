/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package reflexive

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"

	"brique_engine/engine/shared"
)

// Vocabulary sources are reconstructed transiently for exports, migration and rebuilds.
// Keep explicit enrichment apart from observations accumulated by Context, so
// excluding one branch can retract just its own contributions.
type vocabularySources struct {
	Manual   map[string]any            `json:"manual"`
	Observed map[string]map[string]any `json:"observed"`
	Legacy   map[string]any            `json:"legacy,omitempty"`
}

func vocabularySourcesPath(root string) string {
	return filepath.Join(root, projectionDirName, "vocabulary.sources.json")
}

// Former JSON snapshot name, retained solely to migrate old projections.
func pendingVocabularySourcesPath(root, generation string) string {
	return vocabularySourcesPath(root) + "." + filepath.Base(generation) + ".pending"
}

func readVocabularySources(root string, db sqlExec) (*vocabularySources, error) {
	has, err := hasVocabularyProvenance(db)
	if err != nil {
		return nil, err
	}
	if has {
		return normalizedVocabularySources(db)
	}
	return readLegacyVocabularySources(root, db)
}

func readLegacyVocabularySources(root string, db sqlExec) (*vocabularySources, error) {
	raw, err := os.ReadFile(pendingVocabularySourcesPath(root, dbPath(root)))
	if os.IsNotExist(err) {
		raw, err = os.ReadFile(vocabularySourcesPath(root))
	}
	if err == nil {
		var sources vocabularySources
		if err := json.Unmarshal(raw, &sources); err != nil {
			return nil, fmt.Errorf("invalid vocabulary sources: %w", err)
		}
		if sources.Manual == nil || sources.Observed == nil {
			return nil, fmt.Errorf("vocabulary sources must contain manual and observed objects")
		}
		return &sources, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}

	// An older projection only has a merged vocabulary. Attribute the values
	// still observable in its indexed elements to those Contexts. Keep the
	// remaining, unattributable legacy vocabulary separately from explicit enrichment.
	legacy, err := loadVocabulary(root)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if os.IsNotExist(err) && db != nil {
		legacy, err = vocabularyFromLegacyNodes(db)
		if err != nil {
			return nil, err
		}
	}
	sources := &vocabularySources{Manual: map[string]any{}, Observed: map[string]map[string]any{}}
	if db != nil {
		var exists int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='elements'`).Scan(&exists); err != nil {
			return nil, err
		}
		if exists != 0 {
			observed, err := observeVocabularyContexts(db, nil)
			if err != nil {
				return nil, err
			}
			sources.observe(observed)
		}
	}
	sources.Legacy = vocabularyDifference(filterVocabulary(normalizeVocabularyLeafLists(legacy)), sources.merged())
	return sources, nil
}

// Capture legacy provenance before incremental indexing deletes any old rows.
// Install and commit all links before removing the superseded source snapshot.
func ensureVocabularySources(root string, db *sql.DB) error {
	has, err := hasVocabularyProvenance(db)
	if err != nil {
		return err
	}
	if has {
		return removeLegacyVocabularySources(root)
	}
	sources, err := readLegacyVocabularySources(root, db)
	if err != nil {
		return err
	}
	repair, err := vocabularyNeedsRepair(root, db)
	if err != nil {
		return err
	}
	if repair {
		observed, err := observeVocabularyContexts(db, nil)
		if err != nil {
			return err
		}
		sources.observe(observed)
	}
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := createVocabularyProvenance(tx); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM vocab_nodes`); err != nil {
		return err
	}
	changed, _, err := replaceVocabularySources(tx, sources)
	if err != nil {
		return err
	}
	if err := verifyVocabularyMigration(tx, sources); err != nil {
		return err
	}
	_, overlayErr := os.Stat(vocabularyPath(root))
	if overlayErr != nil && !os.IsNotExist(overlayErr) {
		return overlayErr
	}
	if changed || repair || overlayErr == nil {
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS index_meta (key TEXT PRIMARY KEY, value BLOB NOT NULL)`); err != nil {
			return err
		}
		if err := markVocabularyPending(tx, true); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return removeLegacyVocabularySources(root)
}

// Compare each source's semantic terminal set before deleting the legacy
// snapshot. Ordering of vocabulary possibilities is immaterial.
func verifyVocabularyMigration(db sqlExec, expected *vocabularySources) error {
	actual, err := normalizedVocabularySources(db)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(vocabularyTerminals(expected.Manual), vocabularyTerminals(actual.Manual)) ||
		!reflect.DeepEqual(vocabularyTerminals(expected.Legacy), vocabularyTerminals(actual.Legacy)) {
		return errors.New("vocabulary migration changed explicit or legacy enrichment")
	}
	for name, vocabulary := range expected.Observed {
		if !reflect.DeepEqual(vocabularyTerminals(vocabulary), vocabularyTerminals(actual.Observed[name])) {
			return fmt.Errorf("vocabulary migration changed observations of %s", name)
		}
	}
	return nil
}

func removeLegacyVocabularySources(root string) error {
	for _, path := range []string{vocabularySourcesPath(root), pendingVocabularySourcesPath(root, dbPath(root))} {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func (l *ReflexiveLoop) vocabularySourcesForRebuild() (*vocabularySources, bool, error) {
	root := l.frame.ContextDir
	if _, err := os.Stat(dbPath(root)); err == nil {
		if old, err := l.projection(); err == nil {
			has, schemaErr := hasVocabularyProvenance(old)
			sources, err := readVocabularySources(root, old)
			if schemaErr == nil && has && err != nil {
				return nil, false, err
			}
			if err == nil {
				repair, err := vocabularyNeedsRepair(root, old)
				if err != nil {
					return nil, false, err
				}
				if schemaErr != nil {
					return nil, false, schemaErr
				}
				if repair && !has {
					observed, err := observeVocabularyContexts(old, nil)
					if err != nil {
						return nil, false, err
					}
					sources.observe(observed)
				}
				return sources, repair, nil
			}
		}
	}
	// Recovery from an unreadable old index retains the JSON vocabulary as
	// legacy when the original attribution cannot be reconstructed.
	sources, err := readLegacyVocabularySources(root, nil)
	return sources, false, err
}

// observeVocabularyContexts reads current observations grouped by ownership.
// A nil selection is used for migration, before previously indexed excluded
// Contexts have been dropped.
func observeVocabularyContexts(db sqlExec, selection *projectionSelection) (map[string]map[string]any, error) {
	rows, err := db.Query(`SELECT DISTINCT ctx_id FROM elements ORDER BY ctx_id`)
	if err != nil {
		return nil, err
	}
	var contexts []string
	for rows.Next() {
		var ctxID string
		if err := rows.Scan(&ctxID); err != nil {
			rows.Close()
			return nil, err
		}
		contexts = append(contexts, ctxID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	observed := map[string]map[string]any{}
	for _, ctxID := range contexts {
		if selection != nil {
			excluded, err := selection.excludedAncestor(ctxID)
			if err != nil {
				return nil, err
			}
			if excluded != "" {
				continue
			}
		}
		vocab, err := collectObservedVocabulary(db,
			`SELECT DISTINCT p.path_text, e.element_type FROM kv k JOIN paths p ON p.path_id=k.key_path_id JOIN elements e ON e.row_id=k.element_row WHERE p.path_kind='key' AND e.ctx_id=? ORDER BY p.path_text, e.element_type`, []any{ctxID},
			` WHERE e.ctx_id=?`, []any{ctxID})
		if err != nil {
			return nil, err
		}
		observed[ctxID] = vocab
	}
	return observed, nil
}

func (s *vocabularySources) observe(observations map[string]map[string]any) bool {
	changed := false
	for ctxID, vocabulary := range observations {
		next := mergeVocabulary(s.Observed[ctxID], filterVocabulary(normalizeVocabularyLeafLists(vocabulary)))
		if len(next) != 0 && !reflect.DeepEqual(s.Observed[ctxID], next) {
			s.Observed[ctxID] = next
			changed = true
		}
	}
	return changed
}

func observeVocabularyRows(db sqlExec, rows map[string][]int64) (map[string]map[string]any, error) {
	observed := map[string]map[string]any{}
	for ctxID, ids := range rows {
		vocabulary, err := buildObservedVocabularyForRows(db, ids)
		if err != nil {
			return nil, err
		}
		observed[ctxID] = vocabulary
	}
	return observed, nil
}

func (s *vocabularySources) pruneExcluded(selection *projectionSelection) (bool, error) {
	removed := false
	for ctxID := range s.Observed {
		excluded, err := selection.excludedAncestor(ctxID)
		if err != nil {
			return false, err
		}
		if excluded != "" {
			delete(s.Observed, ctxID)
			removed = true
		}
	}
	return removed, nil
}

func (s *vocabularySources) merged() map[string]any {
	contexts := make([]string, 0, len(s.Observed))
	for ctxID := range s.Observed {
		contexts = append(contexts, ctxID)
	}
	sort.Strings(contexts)
	merged := mergeVocabulary(nil, s.Legacy)
	for _, ctxID := range contexts {
		merged = mergeVocabulary(merged, s.Observed[ctxID])
	}
	return mergeVocabulary(merged, s.Manual)
}

// A new generation is published before its derived files. Its small marker is
// removed only after finalization. No second provenance snapshot is necessary.
func vocabularyExportPendingPath(root, generation string) string {
	return filepath.Join(root, projectionDirName, "vocabulary."+filepath.Base(generation)+".pending")
}

// Meaning changes and the vocabulary files commit separately. Keep a repair
// marker in the projection generation until both have been finalized. A later
// maintenance pass can then recover observations even if no descriptor moved.
func vocabularyNeedsRepair(root string, db sqlExec) (bool, error) {
	for _, path := range []string{vocabularyExportPendingPath(root, dbPath(root)), pendingVocabularySourcesPath(root, dbPath(root))} {
		if _, err := os.Stat(path); err == nil {
			return true, nil
		} else if !os.IsNotExist(err) {
			return false, err
		}
	}
	var exists int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='index_meta'`).Scan(&exists); err != nil || exists == 0 {
		return false, err
	}
	var pending string
	if err := db.QueryRow(`SELECT value FROM index_meta WHERE key='vocabulary_sources_dirty'`).Scan(&pending); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return pending == "1", nil
}

func markVocabularyPending(db sqlExec, pending bool) error {
	value := "0"
	if pending {
		value = "1"
	}
	return setIndexMeta(db, map[string]string{"vocabulary_sources_dirty": value})
}

func finalizeVocabularyState(root string, db sqlExec) error {
	sources, err := normalizedVocabularySources(db)
	if err != nil {
		return err
	}
	if err := writeVocabularyFiles(root, sources.merged(), 0o644); err != nil {
		return err
	}
	return clearVocabularyPending(root, db)
}

func clearVocabularyPending(root string, db sqlExec) error {
	if err := markVocabularyPending(db, false); err != nil {
		return err
	}
	if err := os.Remove(vocabularyExportPendingPath(root, dbPath(root))); err != nil && !os.IsNotExist(err) {
		return err
	}
	return removeLegacyVocabularySources(root)
}

// mergeVocabulary unions values rather than overwriting one Context's values
// with another's. The second source wins only on an incompatible node shape.
func mergeVocabulary(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for key, value := range base {
		out[key] = value
	}
	for key, value := range patch {
		old, exists := out[key]
		if !exists {
			out[key] = value
			continue
		}
		a, aMap := old.(map[string]any)
		b, bMap := value.(map[string]any)
		if aMap && bMap {
			out[key] = mergeVocabulary(a, b)
			continue
		}
		if aMap || bMap {
			if !bMap || len(b) != 0 {
				out[key] = value
			}
			continue
		}
		values := append([]any{}, asAnySlice(old)...)
		for _, v := range asAnySlice(value) {
			present := false
			for _, existing := range values {
				if shared.SemanticValuesEqual(existing, v) {
					present = true
					break
				}
			}
			if !present {
				values = append(values, v)
			}
		}
		out[key] = values
	}
	return out
}

func vocabularyDifference(base, observed map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range base {
		seen, exists := observed[key]
		if !exists {
			out[key] = value
			continue
		}
		a, aMap := value.(map[string]any)
		b, bMap := seen.(map[string]any)
		if aMap && bMap {
			if residual := vocabularyDifference(a, b); len(residual) != 0 {
				out[key] = residual
			}
			continue
		}
		if aMap || bMap {
			if !aMap || len(a) != 0 {
				out[key] = value
			}
			continue
		}
		var residual []any
		for _, v := range asAnySlice(value) {
			found := false
			for _, match := range asAnySlice(seen) {
				if shared.SemanticValuesEqual(v, match) {
					found = true
					break
				}
			}
			if !found {
				residual = append(residual, v)
			}
		}
		if len(residual) != 0 {
			out[key] = residual
		}
	}
	return out
}
