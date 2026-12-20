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

package matter

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

// diskHasMatter
//
// Functional role (Brique DSL):
// - test presence of `matter/<id>.matter.json` on disk for one matter id.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - probes `matter/<id>.matter.json` on disk.
//
// Inputs:
// - receiver `l *MatterLoop`.
// - matterID string.
//
//
// Outputs:
//
// - returns bool.
//
//
// Contract:
// - Missing context dir or empty matter id yields `false`.
//

func (l *MatterLoop) diskHasMatter(matterID string) bool {
	ctxDir, ok := l.contextDir()
	if !ok || ctxDir == "" || matterID == "" {
		return false
	}
	p := filepath.Join(ctxDir, matterDirName, matterID+matterDescriptorSuffix)
	_, err := os.Stat(p)
	return err == nil
}

// diskHasStructure
//
// Functional role (Brique DSL):
// - test presence of `structure/<id>.json` on disk for one structure id.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - probes `structure/<id>.json` on disk.
//
// Inputs:
// - receiver `l *MatterLoop`.
// - structureID string.
//
//
// Outputs:
//
// - returns bool.
//
//
// Contract:
// - Missing context dir or empty structure id yields `false`.
//

func (l *MatterLoop) diskHasStructure(structureID string) bool {
	ctxDir, ok := l.contextDir()
	if !ok || ctxDir == "" || structureID == "" {
		return false
	}
	p := filepath.Join(ctxDir, structureDirName, structureID+".json")
	_, err := os.Stat(p)
	return err == nil
}

// loadMatterEntryFromDisk
//
// Functional role (Brique DSL):
// - load one matter document from disk (flat `matter/<id>.matter.json`) and project its `brique` section into catalog entry form.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - reads and decodes one `matter/<id>/matter.json` file from disk.
//
// Inputs:
//
// - matterID string.
//
//
// Outputs:
//
// - returns (CatalogEntry, error).
//
//
// Contract:
// - Missing `brique.kind` is stamped as `matter` in the returned cache entry only.
//

func (l *MatterLoop) loadMatterEntryFromDisk(matterID string) (CatalogEntry, error) {
	ctxDir, ok := l.contextDir()
	if !ok || ctxDir == "" || matterID == "" {
		return CatalogEntry{}, fmt.Errorf("missing context dir or matter id")
	}
	p := filepath.Join(ctxDir, matterDirName, matterID+matterDescriptorSuffix)
	b, err := os.ReadFile(p)
	if err != nil {
		return CatalogEntry{}, err
	}
	var doc map[string]any
	if err := shared.DecodeJSONUseNumber(b, &doc); err != nil {
		return CatalogEntry{}, err
	}
	syn, _ := doc[circulation.KeyBrique].(map[string]any)
	if syn == nil {
		syn = map[string]any{}
	}
	// best-effort kind stamping in cache (disk remains source of truth)
	if _, ok := syn[circulation.KeyKind]; !ok {
		syn[circulation.KeyKind] = circulation.ValueEntryKindMatter
	}
	return CatalogEntry{Brique: syn}, nil
}

// loadStructureEntryFromDisk
//
// Functional role (Brique DSL):
// - load one structure document from disk and project its `brique` section into catalog entry form.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - reads and decodes one `structure/<id>.json` file from disk.
//
// Inputs:
//
// - structureID string.
//
//
// Outputs:
//
// - returns (CatalogEntry, error).
//
//
// Contract:
// - Missing `brique.kind` is stamped as `structure` in the returned cache entry only.
//

func (l *MatterLoop) loadStructureEntryFromDisk(structureID string) (CatalogEntry, error) {
	ctxDir, ok := l.contextDir()
	if !ok || ctxDir == "" || structureID == "" {
		return CatalogEntry{}, fmt.Errorf("missing context dir or structure id")
	}
	p := filepath.Join(ctxDir, structureDirName, structureID+".json")
	b, err := os.ReadFile(p)
	if err != nil {
		return CatalogEntry{}, err
	}
	var doc map[string]any
	if err := shared.DecodeJSONUseNumber(b, &doc); err != nil {
		return CatalogEntry{}, err
	}
	syn, _ := doc[circulation.KeyBrique].(map[string]any)
	if syn == nil {
		syn = map[string]any{}
	}
	if _, ok := syn[circulation.KeyKind]; !ok {
		syn[circulation.KeyKind] = circulation.ValueEntryKindStructure
	}
	return CatalogEntry{Brique: syn}, nil
}

// lockFor
//
// Functional role (Brique DSL):
// - return stable process-local mutex for one item lock key, creating it on first use.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - allocates and stores one process-local mutex on first access for a given item id.
//
// Inputs:
//
// - itemID string.
//
//
// Outputs:
//
// - returns the pinned *itemLock.
//
//
// Contract:
// - Empty item id yields `nil`.
//

// itemLock is one per-item lock. lockFor pins it for its caller, and the Unlock (or RUnlock) that
// ends the caller's hold releases the pin: an entry exists only while someone holds or waits for
// it, so identifiers read once, or that never existed, leave nothing behind (D-10). Every caller
// locks the item once after lockFor and unlocks it once.
type itemLock struct {
	sync.RWMutex
	owner *MatterLoop
	key   string
	refs  int
}

func (lock *itemLock) Unlock() {
	lock.RWMutex.Unlock()
	lock.owner.unpin(lock)
}

func (lock *itemLock) RUnlock() {
	lock.RWMutex.RUnlock()
	lock.owner.unpin(lock)
}

func (l *MatterLoop) lockFor(itemID string) *itemLock {
	if itemID == "" {
		return nil
	}
	l.lockMu.Lock()
	defer l.lockMu.Unlock()
	lock := l.locks[itemID]
	if lock == nil {
		lock = &itemLock{owner: l, key: itemID}
		l.locks[itemID] = lock
	}
	lock.refs++
	return lock
}

func (l *MatterLoop) unpin(lock *itemLock) {
	l.lockMu.Lock()
	defer l.lockMu.Unlock()
	if lock.refs--; lock.refs <= 0 && l.locks[lock.key] == lock {
		delete(l.locks, lock.key)
	}
}

// contextDir
//
// Functional role (Brique DSL):
// - resolve current context directory from MatterLoop frame.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
//
// - none.
//
//
// Outputs:
//
// - returns (string, bool).
//
//
// Contract:
// - Returns `(empty,false)` when frame or `ContextDir` is unavailable.
//

func (l *MatterLoop) contextDir() (string, bool) {
	// assumption: ContextRegistry/frame knows context root dir.
	if l.frame == nil {
		return "", false
	}
	// Best-effort: try common names; adjust if your struct differs.
	// If you have a single canonical field, replace this logic.
	if l.frame.ContextDir != "" {
		return l.frame.ContextDir, true
	}
	return "", false
}

// matterRoot
//
// Functional role (Brique DSL):
// - derive absolute matter root directory under current context.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
//
// - none.
//
//
// Outputs:
//
// - returns (string, bool).
//
//
// Contract:
// - Fails closed when context dir is unavailable.
//

func (l *MatterLoop) matterRoot() (string, bool) {
	ctxDir, ok := l.contextDir()
	if !ok || ctxDir == "" {
		return "", false
	}
	return filepath.Join(ctxDir, matterDirName), true
}

// matterJSONPath
//
// Functional role (Brique DSL):
// - derive absolute `<id>.matter.json` path for one matter id (flat layout, no per-id directory).
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
//
// - matterID string.
//
//
// Outputs:
//
// - returns (string, bool).
//
//
// Contract:
// - Path derivation depends on successful `matterRoot` resolution.
//

func (l *MatterLoop) matterJSONPath(matterID string) (string, bool) {
	root, ok := l.matterRoot()
	if !ok {
		return "", false
	}
	return filepath.Join(root, matterID+matterDescriptorSuffix), true
}

// dataBinPath
//
// Functional role (Brique DSL):
// - derive absolute `<id>.<ext>` payload path for one matter id (flat layout, no per-id directory).
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
//
// - matterID string.
// - ext string (payload file extension, derived from `functional.format` or defaulted to "data").
//
//
// Outputs:
//
// - returns (string, bool).
//
//
// Contract:
// - Path derivation depends on successful `matterRoot` resolution.
//

func (l *MatterLoop) dataBinPath(matterID string, ext string) (string, bool) {
	root, ok := l.matterRoot()
	if !ok {
		return "", false
	}
	if !validSubstanceFormat(ext) {
		return "", false
	}
	return filepath.Join(root, matterID+"."+ext), true
}

// structureRoot
//
// Functional role (Brique DSL):
// - derive absolute structure root directory under current context.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Outbound Message:
// - Valid:
//   - forwards the provided message to Comm.
// - On error:
//   - none.
//
// State/Storage Effects:
// - may send one message on the Comm family channel.
//
// Inputs:
//
// - none.
//
//
// Outputs:
//
// - returns (string, bool).
//
//
// Contract:
// - Fails closed when context dir is unavailable.
//

func (l *MatterLoop) structureRoot() (string, bool) {
	ctxDir, ok := l.contextDir()
	if !ok || ctxDir == "" {
		return "", false
	}
	return filepath.Join(ctxDir, structureDirName), true
}

// structureJSONPath
//
// Functional role (Brique DSL):
// - derive absolute structure JSON path for one structure id.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
//
// - structureID string.
//
//
// Outputs:
//
// - returns (string, bool).
//
//
// Contract:
// - Empty structure id yields `(empty,false)`.
//

func (l *MatterLoop) structureJSONPath(structureID string) (string, bool) {
	root, ok := l.structureRoot()
	if !ok || root == "" || structureID == "" {
		return "", false
	}
	return filepath.Join(root, structureID+".json"), true
}
