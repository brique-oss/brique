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

	"brique_engine/engine/circulation"
)

// catalogHasMatter
//
// Functional role (Brique DSL):
// - check whether matter exists in runtime catalog cache or on disk fallback.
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
// - reads matter catalog cache.
// - may acquire a per-id mutex.
// - may read matter descriptor from disk and cache it in memory.
//
// Inputs:
//
// - matterID string.
//
//
// Outputs:
//
// - returns bool.
//
//
// Contract:
// - Cache miss falls back to disk presence test without caching the entry.
//

func (l *MatterLoop) catalogHasMatter(matterID string) bool {
	if matterID == "" {
		return false
	}
	l.matterCatalogMu.RLock()
	_, ok := l.catalogMatter[matterID]
	l.matterCatalogMu.RUnlock()
	if ok {
		return true
	}
	// cache miss -> check disk
	return l.diskHasMatter(matterID)
}

// catalogHasStructure
//
// Functional role (Brique DSL):
// - check whether structure exists in runtime catalog cache or on disk fallback.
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
// - reads structure catalog cache.
// - may acquire a per-id mutex.
// - may read structure descriptor from disk and cache it in memory.
//
// Inputs:
//
// - structureID string.
//
//
// Outputs:
//
// - returns bool.
//
//
// Contract:
// - Cache miss falls back to disk presence test without caching the entry.
//

func (l *MatterLoop) catalogHasStructure(structureID string) bool {
	if structureID == "" {
		return false
	}
	l.structCatalogMu.RLock()
	_, ok := l.catalogStructure[structureID]
	l.structCatalogMu.RUnlock()
	if ok {
		return true
	}
	// cache miss -> check disk
	return l.diskHasStructure(structureID)
}

// catalogGetMatter
//
// Functional role (Brique DSL):
// - resolve matter catalog entry from cache, or load and cache it from disk on first access.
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
// - writes one entry into the matter runtime catalog.
//
// Inputs:
//
// - matterID string.
//
//
// Outputs:
//
// - returns (CatalogEntry, bool).
//
//
// Contract:
// - Disk load is serialized per matter id through a dedicated lock key.
// - Failed disk loads are not cached.
//

func (l *MatterLoop) catalogGetMatter(matterID string) (CatalogEntry, bool) {
	if matterID == "" {
		return CatalogEntry{}, false
	}
	l.matterCatalogMu.RLock()
	e, ok := l.catalogMatter[matterID]
	l.matterCatalogMu.RUnlock()
	if ok {
		return e, true
	}

	// slow path: load from disk and cache
	// Use per-id mutex to avoid duplicated loads
	mu := l.lockFor("cat:m:" + matterID)
	mu.Lock()
	defer mu.Unlock()

	// re-check after lock
	l.matterCatalogMu.RLock()
	e, ok = l.catalogMatter[matterID]
	l.matterCatalogMu.RUnlock()
	if ok {
		return e, true
	}

	loaded, err := l.loadMatterEntryFromDisk(matterID)
	if err != nil {
		return CatalogEntry{}, false
	}
	l.matterCatalogMu.Lock()
	l.catalogMatter[matterID] = loaded
	l.matterCatalogMu.Unlock()
	return loaded, true
}

// catalogGetStructure
//
// Functional role (Brique DSL):
// - resolve structure catalog entry from cache, or load and cache it from disk on first access.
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
// - writes one entry into the structure runtime catalog.
//
// Inputs:
//
// - structureID string.
//
//
// Outputs:
//
// - returns (CatalogEntry, bool).
//
//
// Contract:
// - Disk load is serialized per structure id through a dedicated lock key.
//

func (l *MatterLoop) catalogGetStructure(structureID string) (CatalogEntry, bool) {
	if structureID == "" {
		return CatalogEntry{}, false
	}
	l.structCatalogMu.RLock()
	e, ok := l.catalogStructure[structureID]
	l.structCatalogMu.RUnlock()
	if ok {
		return e, true
	}

	// slow path: load from disk and cache
	mu := l.lockFor("cat:s:" + structureID)
	mu.Lock()
	defer mu.Unlock()

	// re-check after lock
	l.structCatalogMu.RLock()
	e, ok = l.catalogStructure[structureID]
	l.structCatalogMu.RUnlock()
	if ok {
		return e, true
	}

	loaded, err := l.loadStructureEntryFromDisk(structureID)
	if err != nil {
		return CatalogEntry{}, false
	}
	l.structCatalogMu.Lock()
	l.catalogStructure[structureID] = loaded
	l.structCatalogMu.Unlock()
	return loaded, true
}

// catalogSetMatter
//
// Functional role (Brique DSL):
// - store or replace one matter entry in runtime catalog cache.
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
// - writes or replaces one entry in the matter runtime catalog.
//
// Inputs:
//
// - matterID string, e CatalogEntry.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Empty matter id is ignored.
// - Existing catalog entry for the same id is overwritten.
//

func (l *MatterLoop) catalogSetMatter(matterID string, e CatalogEntry) {
	if matterID == "" {
		return
	}
	l.matterCatalogMu.Lock()
	l.catalogMatter[matterID] = e
	l.matterCatalogMu.Unlock()
}

// catalogSetStructure
//
// Functional role (Brique DSL):
// - store or replace one structure entry in runtime catalog cache.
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
// - deletes one entry from the structure runtime catalog.
//
// Inputs:
//
// - structureID string, e CatalogEntry.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Empty structure id is ignored.
//

func (l *MatterLoop) catalogSetStructure(structureID string, e CatalogEntry) {
	if structureID == "" {
		return
	}
	l.structCatalogMu.Lock()
	l.catalogStructure[structureID] = e
	l.structCatalogMu.Unlock()
}

// catalogDeleteMatter
//
// Functional role (Brique DSL):
// - delete one matter entry from runtime catalog cache.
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
//   - response.intentionid via `errorResp`.
//   - response.to via `errorResp`.
//   - response.from via `errorResp`.
//   - response.status via `errorResp`.
//   - response.error.origin via `errorResp`.
//   - response.error.code via `errorResp`.
//   - response.error.message via `errorResp`.
//   - response.error.details via `errorResp`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - `circulation.KeyReason`
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
// - On error:
//   - trace fields may be emitted indirectly by `emitResponseError`.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - kind and response when forwarding the error response to Comm.
//   - kind, ts, and trace when forwarding the associated error trace.
//
// State/Storage Effects:
// - deletes one entry from the matter runtime catalog.
//
// Inputs:
//
// - matterID string.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Empty matter id is ignored.
// - Deletion affects only the in-memory catalog; it does not remove files from disk.
//

func (l *MatterLoop) catalogDeleteMatter(matterID string) {
	if matterID == "" {
		return
	}
	l.matterCatalogMu.Lock()
	delete(l.catalogMatter, matterID)
	l.matterCatalogMu.Unlock()
}

// catalogDeleteStructure
//
// Functional role (Brique DSL):
// - delete one structure entry from runtime catalog cache.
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
// - creates the matter directory on disk when absent.
//
// Inputs:
//
// - structureID string.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Empty structure id is ignored.
//

func (l *MatterLoop) catalogDeleteStructure(structureID string) {
	if structureID == "" {
		return
	}
	l.structCatalogMu.Lock()
	delete(l.catalogStructure, structureID)
	l.structCatalogMu.Unlock()
}

// mustContextDirOrErr
//
// Functional role (Brique DSL):
// - resolve current context dir or emit internal error response when unavailable.
//
//
// Expected Message Fields:
// - intention fields consumed directly or indirectly via `errorResp`:
//   - `intention`
//   - `intention.from`
//   - `intention.intentionid`
//   - `intention.to`
//
// Expected Params Keys/values:
// - none.
//
// Inputs:
//
// - in circulation.Intention.
//
//
// Outputs:
//
// - returns (string, bool).
//
//
// Contract:
// - On failure, response emission happens before returning `(empty,false)`.
//

func (l *MatterLoop) mustContextDirOrErr(in circulation.Intention) (string, bool) {
	ctxDir, ok := l.contextDir()
	if !ok || ctxDir == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInternal, map[string]any{circulation.KeyReason: circulation.ValueReasonMissingContextFrame}, "context dir is missing"))
		return "", false
	}
	return ctxDir, true
}

// ensureMatterRootExists
//
// Functional role (Brique DSL):
// - resolve the shared `matter/` root directory and create it on disk if missing.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Inputs:
// - none.
//
//
// Outputs:
//
// - returns (string, error).
//
//
// Contract:
// - Returns error when context dir cannot be resolved or directory creation fails.
// - Flat layout: `matter/` is shared by all matter ids, no more per-id subdirectory.
//

func (l *MatterLoop) ensureMatterRootExists() (string, error) {
	root, ok := l.matterRoot()
	if !ok {
		return "", fmt.Errorf("missing context dir")
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return root, nil
}
