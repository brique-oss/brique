/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package reflexive

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const (
	manualVocabularySource = "manual"
	legacyVocabularySource = "legacy"
)

// A source names a Context (or one of the two explicit enrichment origins).
// A link points only to a terminal node. Ancestors are shared in vocab_nodes.
// form is empty for ordinary terms; a JSON literal preserves an exceptional
// overlay list shape, and auxiliary links keep its projected descendants alive.
func createVocabularyProvenance(db sqlExec) error {
	if err := createVocabularySchema(db); err != nil {
		return err
	}
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS vocab_sources (
			source_id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE
		)`,
		`CREATE TABLE IF NOT EXISTS vocab_source_nodes (
			source_id INTEGER NOT NULL REFERENCES vocab_sources(source_id) ON DELETE CASCADE,
			node_id INTEGER NOT NULL REFERENCES vocab_nodes(node_id) ON DELETE CASCADE,
			form TEXT NOT NULL DEFAULT '',
			PRIMARY KEY(source_id,node_id,form)
		) WITHOUT ROWID`,
		`CREATE INDEX IF NOT EXISTS idx_vocab_source_nodes_node ON vocab_source_nodes(node_id)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func hasVocabularyProvenance(db sqlExec) (bool, error) {
	if db == nil {
		return false, nil
	}
	var exists int
	err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='vocab_source_nodes'`).Scan(&exists)
	return exists != 0, err
}

type vocabularyTerminal struct {
	path, kind, value, form string
}

// Source terms use the normalized path and value identity already represented
// by vocab_nodes. Only unusual JSON overlay lists need a literal attachment.
func vocabularyTerminals(vocabulary map[string]any) map[vocabularyTerminal]struct{} {
	terms := map[vocabularyTerminal]struct{}{}
	var walk func(any, string, string)
	walk = func(value any, path, form string) {
		switch x := value.(type) {
		case map[string]any:
			if len(x) == 0 && path != "" {
				terms[vocabularyTerminal{path: path, kind: "seg", form: form}] = struct{}{}
			}
			for k, child := range x {
				k = strings.TrimSpace(k)
				if k == "" {
					continue
				}
				childPath := k
				if path != "" {
					childPath = path + "." + k
				}
				walk(child, childPath, form)
			}
		case []any:
			if form == "" {
				literal := len(x) == 0
				for _, item := range x {
					_, text := item.(string)
					_, number := numericVocabularyValue(item)
					literal = literal || (!text && !number)
				}
				if literal {
					raw, _ := json.Marshal(x)
					terms[vocabularyTerminal{path: path, kind: "seg", form: "j:" + string(raw)}] = struct{}{}
					form = "aux"
				}
			}
			for _, item := range x {
				walk(item, path, form)
			}
		case string:
			terms[vocabularyTerminal{path: path, kind: "text", value: x, form: form}] = struct{}{}
		default:
			if v, ok := numericVocabularyValue(x); ok {
				if v == 0 {
					v = 0
				}
				terms[vocabularyTerminal{path: path, kind: "num", value: strconv.FormatFloat(v, 'g', -1, 64), form: form}] = struct{}{}
			}
		}
	}
	walk(filterVocabulary(normalizeVocabularyLeafLists(vocabulary)), "", "")
	return terms
}

func orderedVocabularyTerminals(terms map[vocabularyTerminal]struct{}) []vocabularyTerminal {
	ordered := make([]vocabularyTerminal, 0, len(terms))
	for term := range terms {
		ordered = append(ordered, term)
	}
	sort.Slice(ordered, func(i, j int) bool {
		a, b := ordered[i], ordered[j]
		if a.path != b.path {
			return a.path < b.path
		}
		if a.kind != b.kind {
			return a.kind < b.kind
		}
		if a.value != b.value {
			return a.value < b.value
		}
		return a.form < b.form
	})
	return ordered
}

// Resolve the linked terminals with their complete semantic paths. The path is
// constructed from the existing tree at read time; it is never stored per link.
func storedVocabularyTerminals(db sqlExec, name string) (map[string]map[vocabularyTerminal]int64, error) {
	var where string
	var args []any
	if name != "" {
		where = "WHERE s.name=?"
		args = []any{name}
	}
	return readVocabularyTerminals(db, `SELECT s.name,n.node_id,n.parent_id,CASE WHEN n.kind='seg' THEN n.seg ELSE '' END,
			CASE WHEN n.kind='seg' THEN 'seg' ELSE n.vtype END,
			CASE WHEN n.vtype='text' THEN n.v_text WHEN n.vtype='num' THEN n.v_num ELSE '' END,l.form
		FROM vocab_source_nodes l JOIN vocab_sources s ON s.source_id=l.source_id JOIN vocab_nodes n ON n.node_id=l.node_id `+where, args...)
}

// A projection predating the JSON overlay may still hold vocabulary nodes.
// They can be retained as unattributed terms when the overlay is missing.
func vocabularyFromLegacyNodes(db sqlExec) (map[string]any, error) {
	var exists int
	if err := db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='vocab_nodes'`).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, nil
	}
	stored, err := readVocabularyTerminals(db, `SELECT 'legacy',n.node_id,n.parent_id,CASE WHEN n.kind='seg' THEN n.seg ELSE '' END,
		CASE WHEN n.kind='seg' THEN 'seg' ELSE n.vtype END,
		CASE WHEN n.vtype='text' THEN n.v_text WHEN n.vtype='num' THEN n.v_num ELSE '' END,''
		FROM vocab_nodes n WHERE NOT EXISTS(SELECT 1 FROM vocab_nodes child WHERE child.parent_id=n.node_id)`)
	if err != nil {
		return nil, err
	}
	return vocabularyFromTerminals(stored[legacyVocabularySource])
}

func readVocabularyTerminals(db sqlExec, initial string, args ...any) (map[string]map[vocabularyTerminal]int64, error) {
	rows, err := db.Query(`WITH RECURSIVE linked(name,node_id,parent_id,path,kind,value,form) AS (`+initial+`
		UNION ALL
		SELECT l.name,l.node_id,n.parent_id,n.seg || CASE WHEN l.path='' THEN '' ELSE '.' || l.path END,l.kind,l.value,l.form
		FROM linked l JOIN vocab_nodes n ON n.node_id=l.parent_id
	) SELECT name,node_id,path,kind,value,form FROM linked WHERE parent_id IS NULL ORDER BY name,node_id,form`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]map[vocabularyTerminal]int64{}
	for rows.Next() {
		var source string
		var id int64
		var term vocabularyTerminal
		var value any
		if err := rows.Scan(&source, &id, &term.path, &term.kind, &value, &term.form); err != nil {
			return nil, err
		}
		if term.kind == "num" {
			if number, ok := numericVocabularyValue(value); ok {
				term.value = strconv.FormatFloat(number, 'g', -1, 64)
			} else {
				return nil, fmt.Errorf("invalid numeric vocabulary node %d", id)
			}
		} else if str, ok := value.(string); ok {
			term.value = str
		}
		if out[source] == nil {
			out[source] = map[vocabularyTerminal]int64{}
		}
		out[source][term] = id
	}
	return out, rows.Err()
}

func vocabularyFromTerminals(terms map[vocabularyTerminal]int64) (map[string]any, error) {
	vocabulary := map[string]any{}
	keys := map[vocabularyTerminal]struct{}{}
	for term := range terms {
		keys[term] = struct{}{}
	}
	for _, term := range orderedVocabularyTerminals(keys) {
		if term.form == "aux" {
			continue
		}
		if strings.HasPrefix(term.form, "j:") {
			var literal []any
			if err := json.Unmarshal([]byte(term.form[2:]), &literal); err != nil {
				return nil, err
			}
			path := strings.Split(term.path, ".")
			current := vocabulary
			for _, segment := range path[:len(path)-1] {
				child, ok := current[segment].(map[string]any)
				if !ok {
					child = map[string]any{}
					current[segment] = child
				}
				current = child
			}
			current[path[len(path)-1]] = literal
			continue
		}
		switch term.kind {
		case "seg":
			addObservedPath(vocabulary, term.path)
		case "text":
			addObservedValue(vocabulary, term.path, term.value)
		case "num":
			number, err := strconv.ParseFloat(term.value, 64)
			if err != nil {
				return nil, err
			}
			addObservedValue(vocabulary, term.path, number)
		}
	}
	return vocabulary, nil
}

func normalizedVocabularySources(db sqlExec) (*vocabularySources, error) {
	stored, err := storedVocabularyTerminals(db, "")
	if err != nil {
		return nil, err
	}
	sources := &vocabularySources{Manual: map[string]any{}, Observed: map[string]map[string]any{}}
	for name, terms := range stored {
		vocabulary, err := vocabularyFromTerminals(terms)
		if err != nil {
			return nil, err
		}
		switch name {
		case manualVocabularySource:
			sources.Manual = vocabulary
		case legacyVocabularySource:
			sources.Legacy = vocabulary
		default:
			sources.Observed[name] = vocabulary
		}
	}
	return sources, nil
}

func ensureVocabularyTerminal(db sqlExec, term vocabularyTerminal, paths map[string]int64) (int64, int, error) {
	parent, exists := paths[term.path]
	if !exists {
		id, err := vocabEnsureSegPath(db, term.path)
		if err != nil {
			return 0, 0, err
		}
		if id == nil {
			return 0, 0, errors.New("empty vocabulary terminal path")
		}
		parent = *id
		paths[term.path] = parent
	}
	if term.kind == "seg" {
		return parent, 0, nil
	}
	var insert, lookup string
	var value any = term.value
	if term.kind == "text" {
		insert = `INSERT OR IGNORE INTO vocab_nodes(parent_id,kind,vtype,v_text) VALUES(?,'val','text',?)`
		lookup = `SELECT node_id FROM vocab_nodes WHERE parent_id=? AND kind='val' AND vtype='text' AND v_text=?`
	} else {
		num, err := strconv.ParseFloat(term.value, 64)
		if err != nil {
			return 0, 0, err
		}
		value = num
		insert = `INSERT OR IGNORE INTO vocab_nodes(parent_id,kind,vtype,v_num) VALUES(?,'val','num',?)`
		lookup = `SELECT node_id FROM vocab_nodes WHERE parent_id=? AND kind='val' AND vtype='num' AND v_num=?`
	}
	res, err := db.Exec(insert, parent, value)
	if err != nil {
		return 0, 0, err
	}
	added, err := res.RowsAffected()
	if err != nil {
		return 0, 0, err
	}
	var id int64
	err = db.QueryRow(lookup, parent, value).Scan(&id)
	return id, int(added), err
}

// Prune only changed terminals and their ancestors. A node survives whenever
// another source claims it or it still has a child. The foreign keys protect
// all associations on explicit vocabulary deletion.
func pruneVocabularyNodes(db sqlExec, candidates []int64) error {
	for _, id := range candidates {
		for id != 0 {
			var parent sql.NullInt64
			err := db.QueryRow(`SELECT parent_id FROM vocab_nodes WHERE node_id=?`, id).Scan(&parent)
			if errors.Is(err, sql.ErrNoRows) {
				break
			}
			if err != nil {
				return err
			}
			res, err := db.Exec(`DELETE FROM vocab_nodes WHERE node_id=?
				AND NOT EXISTS(SELECT 1 FROM vocab_source_nodes WHERE node_id=?)
				AND NOT EXISTS(SELECT 1 FROM vocab_nodes WHERE parent_id=?)`, id, id, id)
			if err != nil {
				return err
			}
			removed, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if removed == 0 {
				break
			}
			id = parent.Int64
		}
	}
	return nil
}

// Replace the links for one source by their difference, keeping shared node
// identities and paths. Callers hold the projection lock and a transaction.
func replaceVocabularySource(db sqlExec, name string, previous map[vocabularyTerminal]int64, next map[string]any, paths map[string]int64) (bool, int, error) {
	wanted := vocabularyTerminals(next)
	if len(previous) == len(wanted) {
		equal := true
		for term := range wanted {
			if _, ok := previous[term]; !ok {
				equal = false
				break
			}
		}
		if equal {
			return false, 0, nil
		}
	}
	if _, err := db.Exec(`INSERT OR IGNORE INTO vocab_sources(name) VALUES(?)`, name); err != nil {
		return false, 0, err
	}
	var sourceID int64
	if err := db.QueryRow(`SELECT source_id FROM vocab_sources WHERE name=?`, name).Scan(&sourceID); err != nil {
		return false, 0, err
	}
	added := 0
	for _, term := range orderedVocabularyTerminals(wanted) {
		if _, ok := previous[term]; ok {
			continue
		}
		id, count, err := ensureVocabularyTerminal(db, term, paths)
		if err != nil {
			return false, 0, err
		}
		added += count
		if _, err := db.Exec(`INSERT OR IGNORE INTO vocab_source_nodes(source_id,node_id,form) VALUES(?,?,?)`, sourceID, id, term.form); err != nil {
			return false, 0, err
		}
	}
	var candidates []int64
	for term, id := range previous {
		if _, ok := wanted[term]; ok {
			continue
		}
		if _, err := db.Exec(`DELETE FROM vocab_source_nodes WHERE source_id=? AND node_id=? AND form=?`, sourceID, id, term.form); err != nil {
			return false, 0, err
		}
		candidates = append(candidates, id)
	}
	if len(wanted) == 0 {
		if _, err := db.Exec(`DELETE FROM vocab_sources WHERE source_id=?`, sourceID); err != nil {
			return false, 0, err
		}
	}
	if len(candidates) != 0 {
		if err := pruneVocabularyNodes(db, candidates); err != nil {
			return false, 0, err
		}
		// A later source may recreate a pruned path under a different node id.
		clear(paths)
	}
	return true, added, nil
}

func addVocabularyObservations(db sqlExec, observations map[string]map[string]any) (bool, error) {
	changed := false
	paths := map[string]int64{}
	for name, patch := range observations {
		stored, err := storedVocabularyTerminals(db, name)
		if err != nil {
			return false, err
		}
		previous := stored[name]
		old, err := vocabularyFromTerminals(previous)
		if err != nil {
			return false, err
		}
		updated, _, err := replaceVocabularySource(db, name, previous, mergeVocabulary(old, patch), paths)
		if err != nil {
			return false, err
		}
		changed = changed || updated
	}
	return changed, nil
}

func replaceVocabularySources(db sqlExec, sources *vocabularySources) (bool, int, error) {
	stored, err := storedVocabularyTerminals(db, "")
	if err != nil {
		return false, 0, err
	}
	wanted := map[string]map[string]any{manualVocabularySource: sources.Manual, legacyVocabularySource: sources.Legacy}
	for name, v := range sources.Observed {
		wanted[name] = v
	}
	for name := range stored {
		if _, ok := wanted[name]; !ok {
			wanted[name] = nil
		}
	}
	changed := false
	added := 0
	paths := map[string]int64{}
	for name, vocabulary := range wanted {
		updated, count, err := replaceVocabularySource(db, name, stored[name], vocabulary, paths)
		if err != nil {
			return false, 0, err
		}
		changed = changed || updated
		added += count
	}
	return changed, added, nil
}

// Exclusion uses the source dictionary and indexed links, including observations
// of descriptors that have since been deleted. It never rescans their content.
func pruneExcludedVocabularySources(db sqlExec, selection *projectionSelection) (bool, error) {
	rows, err := db.Query(`SELECT source_id,name FROM vocab_sources WHERE name LIKE '/root%'`)
	if err != nil {
		return false, err
	}
	var excluded []int64
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			rows.Close()
			return false, err
		}
		ancestor, err := selection.excludedAncestor(name)
		if err != nil {
			rows.Close()
			return false, err
		}
		if ancestor != "" {
			excluded = append(excluded, id)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, err
	}
	rows.Close()
	return deleteVocabularySources(db, excluded)
}

func pruneVocabularySubtree(db sqlExec, ctxID string) (bool, error) {
	rows, err := db.Query(`SELECT source_id FROM vocab_sources WHERE name=? OR (name>=? AND name<?)`, ctxID, ctxID+"/", ctxID+"0")
	if err != nil {
		return false, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return false, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, err
	}
	rows.Close()
	return deleteVocabularySources(db, ids)
}

func deleteVocabularySources(db sqlExec, excluded []int64) (bool, error) {
	var candidates []int64
	for _, id := range excluded {
		links, err := db.Query(`SELECT node_id FROM vocab_source_nodes WHERE source_id=?`, id)
		if err != nil {
			return false, err
		}
		for links.Next() {
			var node int64
			if err := links.Scan(&node); err != nil {
				links.Close()
				return false, err
			}
			candidates = append(candidates, node)
		}
		if err := links.Err(); err != nil {
			links.Close()
			return false, err
		}
		links.Close()
		if _, err := db.Exec(`DELETE FROM vocab_sources WHERE source_id=?`, id); err != nil {
			return false, err
		}
	}
	return len(excluded) > 0, pruneVocabularyNodes(db, candidates)
}
