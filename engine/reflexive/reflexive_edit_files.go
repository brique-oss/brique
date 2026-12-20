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

package reflexive

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/shared"
	"brique_engine/platform/filesystem"
)

// meaningPathFor
//
// Functional role (Brique DSL):
// - >switch on normalized item type:
//   - resolve context/capacity/schema/document meaning descriptor path
//   - reject matter/structure as matter-loop-owned
//   - reject unsupported or missing identifiers
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Inputs:
// - ctxDir, t, id string.
//
//
// Outputs:
// - returns (diskPath string, navPath string, err error).
//
//
// Contract:
// - Returns both absolute disk path and slash-normalized navigation path.

func meaningPathFor(ctxDir, t, id string) (diskPath string, navPath string, err error) {
	t = normType(t)
	id = strings.TrimSpace(id)

	switch t {
	case circulation.ValueContext:
		// context meaning is always context.json
		navPath = ContextDescriptorFilename
		diskPath = filepath.Join(ctxDir, ContextDescriptorFilename)
		return
	case circulation.ValueCapacity:
		if id == "" {
			return "", "", fmt.Errorf("capacity name is required")
		}
		id = shared.FoldElementName(id)
		if err := validElementName(id); err != nil {
			return "", "", err
		}
		navPath = filepath.ToSlash(filepath.Join(circulation.ValueCapacity, id+CapacityDescriptorExt))
		diskPath = filepath.Join(ctxDir, circulation.ValueCapacity, id+CapacityDescriptorExt)
		return
	case circulation.ValueSchema:
		if id == "" {
			return "", "", fmt.Errorf("schema name is required")
		}
		id = shared.FoldElementName(id)
		if err := validElementName(id); err != nil {
			return "", "", err
		}
		navPath = filepath.ToSlash(filepath.Join(circulation.ValueSchema, id+SchemaDescriptorExt))
		diskPath = filepath.Join(ctxDir, circulation.ValueSchema, id+SchemaDescriptorExt)
		return
	case circulation.ValueDocument:
		if id == "" {
			return "", "", fmt.Errorf("document name is required")
		}
		id = shared.FoldElementName(id)
		if err := validElementName(id); err != nil {
			return "", "", err
		}
		navPath = filepath.ToSlash(filepath.Join(circulation.ValueDocument, id+DocumentDescriptorExt))
		diskPath = filepath.Join(ctxDir, circulation.ValueDocument, id+DocumentDescriptorExt)
		return
	case circulation.ValueMatter, circulation.ValueStructure:
		return "", "", fmt.Errorf("%s is owned by matter loop", t)
	default:
		return "", "", fmt.Errorf("unsupported type %q", t)
	}
}

// contextChildDir
//
// Functional role (Brique DSL):
// - validate child context name and resolve existing child context directory under current context.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Inputs:
// - ctxDir, child string.
//
//
// Outputs:
// - returns (string, error).
//
//
// Contract:
// - Reports failure via returned `error`; callers convert it to the appropriate circulation response semantics.

func contextChildDir(ctxDir, child string) (string, error) {
	child = strings.TrimSpace(child)
	if child == "" || child == "." || child == ".." {
		return "", fmt.Errorf("invalid context name")
	}
	if strings.Contains(child, "/") || strings.Contains(child, "\\") {
		return "", fmt.Errorf("context name must be a single segment")
	}
	dir := filepath.Join(ctxDir, child)
	// must be a directory containing context.json
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("context not found")
	}
	if _, err := os.Stat(filepath.Join(dir, ContextDescriptorFilename)); err != nil {
		return "", fmt.Errorf("context not found")
	}
	return dir, nil
}

// resolveDestinationContextDir
//
// Functional role (Brique DSL):
// - resolve an absolute context id (e.g. "/root/app_test") to its existing
//   context directory on disk, scoped to the current instance root.
//
// Inputs:
// - selfCtxID, selfCtxDir, destCtxID string.
//
// Outputs:
// - returns (string, error).
//
// Contract:
// - selfCtxID/selfCtxDir locate the instance root ("/root" -> the directory
//   that is selfCtxDir with selfCtxID's "/root"-relative suffix stripped).
// - destCtxID must be an absolute path rooted at shared.RootContextID.
// - Reports failure via returned `error`; callers convert it to the
//   appropriate circulation response semantics.

func resolveDestinationContextDir(selfCtxID, selfCtxDir, destCtxID string) (string, error) {
	// One rule for every family that writes into another context (Matter and Reflexive).
	return shared.ResolveDestinationContextDir(selfCtxID, selfCtxDir, destCtxID)
}

// updateParentChildListLocked serializes the read-modify-write of a parent
// descriptor so that concurrent creations or deletions never lose an entry.
func (l *ReflexiveLoop) updateParentChildListLocked(ctxDir string, child string, present bool) error {
	unlock := l.lockEditPath(filepath.Join(ctxDir, ContextDescriptorFilename))
	defer unlock()
	return updateParentChildList(ctxDir, child, present)
}

func updateParentChildList(ctxDir string, child string, present bool) error {
	child = strings.TrimSpace(child)
	if child == "" || strings.Contains(child, "/") || strings.Contains(child, "\\") {
		return fmt.Errorf("invalid child context name")
	}

	descPath := filepath.Join(ctxDir, ContextDescriptorFilename)
	b, err := os.ReadFile(descPath)
	if err != nil {
		return err
	}
	doc, err := parseOrderedJSON(b)
	if err != nil || doc == nil || doc.kind != 'o' {
		if err == nil {
			err = fmt.Errorf("invalid json object")
		}
		return err
	}
	syn := doc.objectValue(circulation.KeyBrique)

	set := map[string]struct{}{}
	if raw, ok := syn.get(configuration.KeyChildList); ok && raw.kind == 'a' {
		for _, it := range raw.array {
			if s, ok := it.scalar.(string); ok {
				s = strings.TrimSpace(s)
				if s != "" {
					set[s] = struct{}{}
				}
			}
		}
	}
	if present {
		set[child] = struct{}{}
	} else {
		delete(set, child)
	}

	list := make([]string, 0, len(set))
	for s := range set {
		list = append(list, s)
	}
	sort.Strings(list)
	out := make([]any, 0, len(list))
	for _, s := range list {
		out = append(out, s)
	}
	syn.set(configuration.KeyChildList, orderedJSONFromAny(out))
	return atomicWriteOrderedJSON(descPath, doc)
}

// atomicWriteFile
//
// Functional role (Brique DSL):
// - >sequence:
//   - ensure parent directory exists
//   - write data into sibling temporary file
//   - atomically replace target path with temporary file
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Inputs:
// - absPath string, data []byte, perm os.FileMode.
//
//
// Outputs:
// - returns error.
//
//
// Contract:
// - Reports failure via returned `error`; callers convert it to the appropriate circulation response semantics.

func atomicWriteFile(absPath string, data []byte, perm os.FileMode) error {
	return filesystem.WriteFileAtomic(absPath, data, perm)
}

// editLock is a per-path mutex with a holder count so that idle entries can
// be dropped instead of accumulating for the lifetime of the loop.
type editLock struct {
	mu      sync.Mutex
	holders int
}

// lockEditPath serializes read-modify-write cycles on one file. The returned
// function releases the lock; the entry disappears once nobody holds or waits.
func (l *ReflexiveLoop) lockEditPath(absPath string) func() {
	l.editLocksMu.Lock()
	e := l.editLocks[absPath]
	if e == nil {
		e = &editLock{}
		l.editLocks[absPath] = e
	}
	e.holders++
	l.editLocksMu.Unlock()
	e.mu.Lock()
	var once sync.Once
	return func() {
		once.Do(func() {
			e.mu.Unlock()
			l.editLocksMu.Lock()
			e.holders--
			if e.holders == 0 {
				delete(l.editLocks, absPath)
			}
			l.editLocksMu.Unlock()
		})
	}
}

// copyFileAtomic
//
// Functional role (Brique DSL):
// - >sequence:
//   - ensure the destination parent directory exists
//   - open the source file
//   - stream-copy source bytes into a sibling temporary destination
//   - close the temporary file
//   - atomically replace the target file with the temporary file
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
// - writes `dstAbs` atomically via a temporary sibling file and `filesystem.AtomicReplace`.
//
// Inputs:
// - srcAbs, dstAbs string.
//
// Outputs:
// - returns error.
//
// Contract:
// - Returns exactly one `error`.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func copyFileAtomic(srcAbs, dstAbs string) error {
	return filesystem.CopyFileAtomic(srcAbs, dstAbs, 0o644)
}

// removeAllIfExists
//
// Functional role (Brique DSL):
// - >sequence:
//   - validate non-empty target path
//   - stat the target path
//   - >if target is missing: return success
//   - remove the file or directory tree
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
// - may remove the file or directory tree at `absPath`.
//
// Inputs:
// - absPath string.
//
// Outputs:
// - returns error.
//
// Contract:
// - Returns exactly one `error`.
// - Emits no response, trace, or outbound message.
// - Missing targets are treated as success.

func removeAllIfExists(absPath string) error {
	if strings.TrimSpace(absPath) == "" {
		return fmt.Errorf("empty path")
	}
	if _, err := os.Stat(absPath); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return os.RemoveAll(absPath)
}

// deepCopyJSON
//
// Functional role (Brique DSL):
// - >sequence:
//   - marshal the input value to JSON
//   - unmarshal the JSON bytes into a fresh value
//   - return the cloned JSON-compatible value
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
// - allocates the returned cloned value.
//
// Inputs:
// - v any.
//
// Outputs:
// - returns any.
//
// Contract:
// - Returns exactly one cloned value.
// - Emits no response, trace, or outbound message.
// - Best-effort copy for JSON-shaped values; marshal/unmarshal errors are ignored and may yield nil or zero-shape output.

// ensureDocumentLocalDefault
//
// Functional role (Brique DSL):
// - >sequence:
//   - ensure the `brique` section exists
//   - >if `brique.ref` is set: leave the meaning unchanged
//   - >if `brique.file` is already set: leave the meaning unchanged
//   - derive the default local file path from `docID`
//   - write the default `brique.file`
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
// - may allocate or mutate the `brique` section of `meaning`.
//
// Inputs:
// - docID string, meaning map[string]any.
//
// Outputs:
// - no direct return value; mutates `meaning` in place when default applies.
//
// Contract:
// - Emits no response, trace, or outbound message.
// - Leaves `meaning` unchanged when `brique.ref` or `brique.file` is already set, or when `docID` is empty.

func ensureDocumentLocalDefault(docID string, meaning map[string]any) {
	if meaning == nil {
		return
	}
	syn, _ := meaning[circulation.KeyBrique].(map[string]any)
	if syn == nil {
		syn = map[string]any{}
		meaning[circulation.KeyBrique] = syn
	}

	// If external ref exists => do nothing (ref doc)
	if v, ok := syn[circulation.KeyRef].(string); ok && strings.TrimSpace(v) != "" {
		return
	}

	// If local file already present => do nothing
	if v, ok := syn[circulation.KeyFile].(string); ok && strings.TrimSpace(v) != "" {
		return
	}

	// Deduce local by default: document/<docID>.md
	docID = strings.TrimSpace(docID)
	if docID == "" {
		return
	}
	rel := filepath.ToSlash(filepath.Join(circulation.ValueDocument, docID+".md"))
	syn[circulation.KeyFile] = rel
}

// docLocalPathFromMeaning
//
// Functional role (Brique DSL):
// - >sequence:
//   - require a non-nil meaning document with a `brique` section
//   - >if `brique.ref` is set: classify the document as external
//   - require and normalize `brique.file` for local documents
//   - enforce that the local path stays under `document/`
//   - derive the absolute local file path under `ctxDir`
//   - return local-path metadata or an error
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
// - ctxDir, docID string, meaning map[string]any.
//
// Outputs:
// - returns (rel string, abs string, isLocal bool, err error).
//
// Contract:
// - Returns exactly one `(rel, abs, isLocal, err)` tuple.
// - Emits no response, trace, or outbound message.
// - Returns `isLocal=false` for external refs and a validation error for missing or invalid local declarations.

func docLocalPathFromMeaning(ctxDir, docID string, meaning map[string]any) (rel string, abs string, isLocal bool, err error) {

	if meaning == nil {
		return "", "", false, fmt.Errorf("missing meaning")
	}

	syn, _ := meaning[circulation.KeyBrique].(map[string]any)
	if syn != nil {

		// External reference => not local
		if v, ok := syn[circulation.KeyRef].(string); ok && strings.TrimSpace(v) != "" {
			return "", "", false, nil
		}

		// Local file MUST be explicit and valid
		vAny, ok := syn[circulation.KeyFile]
		if !ok {
			return "", "", false, fmt.Errorf("missing brique.file")
		}
		v, _ := vAny.(string)
		v = strings.TrimSpace(v)
		if v == "" {
			return "", "", false, fmt.Errorf("invalid brique.file")
		}
		rel = normalizeRelPath(v)
		if rel == "" {
			return "", "", false, fmt.Errorf("invalid brique.file")
		}

		// Enforce under document/
		if rel != circulation.ValueDocument && !strings.HasPrefix(rel, circulation.ValueDocument+"/") {
			rel = filepath.ToSlash(filepath.Join(circulation.ValueDocument, rel))
		}

		abs = filepath.Join(ctxDir, filepath.FromSlash(rel))
		return rel, abs, true, nil
	}

	// If brique section is missing, we consider it invalid for document locality.
	return "", "", false, fmt.Errorf("missing brique section")
}

// normalizeRelPath
//
// Functional role (Brique DSL):
// - >sequence:
//   - trim and slash-normalize the input path
//   - reject UNC, drive-qualified, absolute, and traversal paths
//   - clean the relative path
//   - return the normalized relative path or empty string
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
// - p string.
//
// Outputs:
// - returns string.
//
// Contract:
// - Returns exactly one string.
// - Emits no response, trace, or outbound message.
// - Returns the empty string on invalid path forms.

func normalizeRelPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	// Reject obvious absolute/drive/UNC patterns deterministically.
	// (We normalize slashes first, then validate.)
	p = strings.ReplaceAll(p, "\\", "/")
	if strings.HasPrefix(p, "//") {
		return ""
	}
	if strings.Contains(p, ":") {
		return ""
	}
	p = filepath.ToSlash(filepath.Clean(p))
	p = strings.TrimPrefix(p, "/")
	if p == "." || p == ".." || strings.HasPrefix(p, "../") {
		return ""
	}
	return p
}
