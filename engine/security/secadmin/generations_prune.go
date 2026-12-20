/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package secadmin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"brique_engine/engine/security/activation"
)

// KeptGenerations is how many of the latest installed generations a prune keeps. The active
// generation, the requested one and every generation waiting to be adopted are kept as well.
const KeptGenerations = 10

// adoptionWait bounds how long apply --reload waits for the engine to adopt what it installed.
var adoptionWait = 10 * time.Second

// PruneGenerations removes the installed generations nobody needs: it keeps the KeptGenerations
// latest, the one the engine runs, the one a deployment requested and every one after the active
// (the engine adopts them in order). It decides on names alone, so it also frees a directory
// whose generations no longer all verify. Generations carried by the instance are its signed
// history and stay. It returns the removed names.
func (d *Dir) PruneGenerations() ([]string, error) {
	if d.Carrying() {
		return nil, nil
	}
	entries, err := os.ReadDir(d.abs(GenerationsDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() && generationPattern.MatchString(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	if len(names) <= KeptGenerations {
		return nil, nil
	}
	keep := map[string]bool{}
	active, err := d.activeGenerationName()
	if err != nil {
		return nil, err // without knowing what the engine runs, nothing is removed
	}
	keep[active] = true
	request, requested, err := activation.ReadRequest(d.Root, nil)
	if err != nil {
		return nil, err
	}
	if requested {
		keep[request.Generation] = true
	}
	sort.Strings(names) // gNNNNNN: the name order is the revision order
	for index, name := range names {
		if index >= len(names)-KeptGenerations || (active != "" && name > active) {
			keep[name] = true
		}
	}
	// A generation leaves the list with one rename, then is deleted out of it: a crash in the
	// middle of a deletion never leaves a generation that is listed but incomplete.
	if err := os.MkdirAll(d.abs("staging"), 0o700); err != nil {
		return nil, err
	}
	removeLeftPrunings(d.abs("staging"))
	var removed []string
	for _, name := range names {
		if keep[name] {
			continue
		}
		pruned := d.abs(path.Join("staging", prunedPrefix+name))
		if err := os.Rename(d.abs(path.Join(GenerationsDir, name)), pruned); err != nil {
			return removed, fmt.Errorf("remove generation %s: %w", name, err)
		}
		removed = append(removed, name)
		_ = os.RemoveAll(pruned)
	}
	return removed, nil
}

const prunedPrefix = ".pruned-"

// removeLeftPrunings deletes the generations a crash left half deleted out of the list.
func removeLeftPrunings(staging string) {
	entries, err := os.ReadDir(staging)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), prunedPrefix) {
			_ = os.RemoveAll(filepath.Join(staging, entry.Name()))
		}
	}
}

// activeGenerationName is the generation recorded in the activation state, "" when the engine
// never activated one.
func (d *Dir) activeGenerationName() (string, error) {
	if _, err := os.Stat(d.abs("activation-state.json")); errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	content, err := d.readProtected("activation-state.json", 16<<10)
	if err != nil {
		return "", err
	}
	var state struct {
		ActiveGeneration string `json:"active_generation"`
	}
	if err := json.Unmarshal(content, &state); err != nil || !generationPattern.MatchString(state.ActiveGeneration) {
		return "", errors.New("activation state is unreadable")
	}
	return state.ActiveGeneration, nil
}

// finishInstall runs after a generation is installed: it prunes the old ones and, when asked,
// signals the engine and waits for it to adopt the generation.
func (d *Dir) finishInstall(result *ApplyResult, reload bool) {
	if removed, err := d.PruneGenerations(); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("old generations were not pruned: %v", err))
	} else if len(removed) > 0 {
		result.Pruned = removed
	}
	if reload {
		d.reloadAndWait(result)
	}
}

// reloadAndWait signals the engine and waits until its activation state names the generation of
// the result, or a later one. Adopted stays false when no engine runs or when it did not adopt.
func (d *Dir) reloadAndWait(result *ApplyResult) {
	result.Reloaded, result.ReloadNote = d.signalEngine()
	if !result.Reloaded {
		return
	}
	deadline := time.Now().Add(adoptionWait)
	for {
		if active, err := d.ActiveGeneration(); err == nil && active != nil && active.Revision >= result.Revision {
			result.Adopted = true
			return
		}
		if time.Now().After(deadline) {
			result.ReloadNote += fmt.Sprintf("; the engine did not adopt %s within %s: its log says why (brique-sec doctor shows what it runs)",
				result.Generation, adoptionWait)
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}
