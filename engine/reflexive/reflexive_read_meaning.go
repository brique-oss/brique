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
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

// capReadMeaning
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/read.meaning.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *ReflexiveLoop) capReadMeaning(msg circulation.Message) {
	in := msg.Intention
	if in.Params == nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonMissingParams},
			"params.input is required"))
		return
	}

	rawIn, ok := in.Params[circulation.KeyInput].([]any)
	if !ok || len(rawIn) == 0 {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonMissingParams, "field": "input"},
			"params.input must be a non-empty array"))
		return
	}

	results := make([]map[string]any, 0, len(rawIn))
	for _, it := range rawIn {
		item, _ := it.(map[string]any)
		if item == nil {
			results = append(results, meaningItemErr("", "", "", "invalid_item", "input item must be an object"))
			continue
		}

		kind, _ := item[circulation.KeyElementKind].(string)
		name, _ := item[circulation.KeyElementName].(string)
		kind = strings.TrimSpace(strings.ToLower(kind))
		name = strings.TrimSpace(name)

		// sections (always include brique)
		secSet := map[string]struct{}{circulation.KeyBrique: {}}
		if arr, ok := item[circulation.KeySections].([]any); ok {
			for _, s := range arr {
				ss, ok := s.(string)
				if !ok {
					continue
				}
				ss = strings.TrimSpace(strings.ToLower(ss))
				switch ss {
				case "", circulation.ValueModeBrique:
					secSet[circulation.KeyBrique] = struct{}{}
				case circulation.ValueObjective:
					secSet[circulation.ValueObjective] = struct{}{}
				case circulation.ValueFunctional:
					secSet[circulation.ValueFunctional] = struct{}{}
				case circulation.ValueSubjective:
					secSet[circulation.ValueSubjective] = struct{}{}
				default:
					// ignore unknown section (permissive)
				}
			}
		}

		// include_resolution: when false (default), strip functional.#root.resolution for capacity items.
		includeResolution := false
		if v, ok := item[circulation.KeyIncludeResolution].(bool); ok {
			includeResolution = v
		}

		// detail: default "invoke" (capacity items only) reduces functional.#root to {role, inputs, outputs, invocation_notes}; "full" returns everything.
		invokeDetail := true
		if v, ok := item[circulation.KeyDetailParam].(string); ok {
			invokeDetail = strings.TrimSpace(strings.ToLower(v)) != circulation.ValueFull
		}

		// resolve to disk path using constants
		diskPath, navPath, outKind, outName, rerr := resolveMeaningByKind(l.frame.ContextDir, kind, name)
		if rerr != nil {
			results = append(results, meaningItemErr(outKind, outName, navPathOrRaw(navPath, ""), "resolve_failed", rerr.Error()))
			continue
		}

		// scope enforcement
		okScope, serr := ensureWithinDir(l.frame.ContextDir, diskPath)
		if serr != nil || !okScope {
			msg := "scope violation"
			if serr != nil {
				msg = serr.Error()
			}
			results = append(results, meaningItemErr(outKind, outName, navPath, "scope_violation", msg))
			continue
		}

		// read + strict parse
		b, err := os.ReadFile(diskPath)
		if err != nil {
			code := circulation.ValueCodeNotFound
			if !os.IsNotExist(err) {
				code = circulation.ValueCodeReadFail
			}
			results = append(results, meaningItemErr(outKind, outName, navPath, code, err.Error()))
			continue
		}

		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil || doc == nil {
			msg := "invalid json"
			if err != nil {
				msg = err.Error()
			}
			results = append(results, meaningItemErr(outKind, outName, navPath, "invalid_json", msg))
			continue
		}

		orderedDoc, oerr := parseOrderedJSON(b)
		if oerr != nil {
			results = append(results, meaningItemErr(outKind, outName, navPath, "invalid_json", oerr.Error()))
			continue
		}
		filtered := orderedDoc.filteredObject(secSet)
		if kind == circulation.ValueCapacity {
			if funcNode, ok := filtered.get(circulation.ValueFunctional); ok {
				if rootNode, ok := funcNode.get(circulation.KeyDSLRoot); ok {
					if invokeDetail {
						funcNode.set(circulation.KeyDSLRoot, rootNode.filteredObject(map[string]struct{}{
							circulation.KeyRole:            {},
							circulation.KeyInputs:          {},
							circulation.KeyOutputs:         {},
							circulation.KeyInvocationNotes: {},
						}))
					} else if !includeResolution {
						rootNode.deleteKey(circulation.KeyResolution)
					}
				}
			}
		}
		filteredJSON, oerr := marshalOrderedJSON(filtered)
		if oerr != nil {
			results = append(results, meaningItemErr(outKind, outName, navPath, "invalid_json", oerr.Error()))
			continue
		}

		results = append(results, map[string]any{
			circulation.KeyOK:          true,
			circulation.KeyElementKind: outKind,
			circulation.KeyElementName: outName,
			circulation.KeyPath:        navPath,
			circulation.KeyDesc:        json.RawMessage(filteredJSON),
		})
	}

	l.emitResponseOK(in, map[string]any{
		circulation.KeyResult: results,
	})
}

// meaningItemErr
//
// Functional role (Brique DSL):
// - >sequence:
//   - build one normalized failed read.meaning item object
//   - attach the item identity fields
//   - attach the nested error object
//   - return the item payload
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
// - allocates the returned map and nested error map.
//
// Inputs:
// - kind, name, path, code, message string.
//
// Outputs:
// - returns map[string]any.
//
// Contract:
// - Returns exactly one item-shaped payload with `ok=false`.
// - Emits no response, trace, or outbound message.

func meaningItemErr(kind, name, path, code, message string) map[string]any {
	return map[string]any{
		circulation.KeyOK:          false,
		circulation.KeyElementKind: kind,
		circulation.KeyElementName: name,
		circulation.KeyPath:        path,
		circulation.KeyError: map[string]any{
			circulation.KeyCode:    code,
			circulation.KeyMessage: message,
		},
	}
}

// resolveMeaningByKind
//
// Functional role (Brique DSL):
// - >sequence:
//   - normalize the requested output kind and name
//   - reject path-like element names for non-context kinds
//   - dispatch on requested element kind
//   - derive descriptor disk path and navigation path
//   - refuse kinds owned by MatterLoop
//   - return resolved paths or an error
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
// - ctxDir, kind, name string.
//
// Outputs:
// - returns (diskPath, navPath, outKind, outName string, err error).
//
// Contract:
// - Returns exactly one `(diskPath, navPath, outKind, outName, err)` tuple.
// - Emits no response, trace, or outbound message.
// - Refuses matter and structure meaning reads because they are owned by MatterLoop.

func resolveMeaningByKind(ctxDir, kind, name string) (diskPath, navPath, outKind, outName string, err error) {
	outKind = kind
	outName = name

	// Minimal safety: elementname must be an id, not a path.
	// (Scope enforcement is also applied later, but this avoids odd navPath and pointless IO.)
	if strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.Contains(name, "..") {
		// allow empty name for context only (handled below)
		if kind != circulation.ValueContext {
			err = fmt.Errorf("invalid elementname")
			return
		}
	}

	switch kind {
	case circulation.ValueContext:
		// name can be "", ".", or ignored
		outName = ""
		navPath = ContextDescriptorFilename
		diskPath = filepath.Join(ctxDir, ContextDescriptorFilename)
		return

	case circulation.ValueCapacity:
		if name == "" {
			err = fmt.Errorf("capacity elementname is required")
			return
		}
		name = shared.FoldElementName(name)
		if err = validElementName(name); err != nil {
			return
		}
		navPath = filepath.ToSlash(filepath.Join(circulation.ValueCapacity, name+CapacityDescriptorExt))
		diskPath = filepath.Join(ctxDir, circulation.ValueCapacity, name+CapacityDescriptorExt)
		return

	case circulation.ValueSchema:
		if name == "" {
			err = fmt.Errorf("schema elementname is required")
			return
		}
		name = shared.FoldElementName(name)
		if err = validElementName(name); err != nil {
			return
		}
		navPath = filepath.ToSlash(filepath.Join(circulation.ValueSchema, name+SchemaDescriptorExt))
		diskPath = filepath.Join(ctxDir, circulation.ValueSchema, name+SchemaDescriptorExt)
		return

	case circulation.ValueDocument:
		if name == "" {
			err = fmt.Errorf("document elementname is required")
			return
		}
		name = shared.FoldElementName(name)
		if err = validElementName(name); err != nil {
			return
		}
		navPath = filepath.ToSlash(filepath.Join(circulation.ValueDocument, name+DocumentDescriptorExt))
		diskPath = filepath.Join(ctxDir, circulation.ValueDocument, name+DocumentDescriptorExt)
		return

	case circulation.ValueStructure:
		// meaning read is owned by MatterLoop (Reflexive must not read structure descriptors directly).
		err = fmt.Errorf("structure is owned by matter loop")
		return

	case circulation.ValueMatter:
		// meaning read is owned by MatterLoop (Reflexive must not read structure descriptors directly).
		err = fmt.Errorf("matter is owned by matter loop")
		return

	default:
		err = fmt.Errorf("unsupported elementkind %q", kind)
		return
	}
}

// filterSections
//
// Functional role (Brique DSL):
// - >sequence:
//   - >if document is nil or the requested section set is empty: return the original document
//   - sort requested section keys deterministically
//   - copy only matching top-level sections into a new map
//   - return the filtered document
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
// - allocates the returned filtered map when filtering is applied.
//
// Inputs:
// - doc map[string]any, secSet map[string]struct{}.
//
// Outputs:
// - returns map[string]any.
//
// Contract:
// - Returns exactly one `map[string]any`.
// - Emits no response, trace, or outbound message.
// - Returns the original `doc` unchanged when the section set is empty.

func filterSections(doc map[string]any, secSet map[string]struct{}) map[string]any {
	if doc == nil || len(secSet) == 0 {
		return doc
	}
	out := make(map[string]any, len(secSet))
	keys := make([]string, 0, len(secSet))
	for k := range secSet {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v, ok := doc[k]; ok {
			out[k] = v
		}
	}
	return out
}

// navPathOrRaw
//
// Functional role (Brique DSL):
// - >sequence:
//   - trim and test the normalized navigation path
//   - return the navigation path when present
//   - otherwise return the raw path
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
// - nav, raw string.
//
// Outputs:
// - returns string.
//
// Contract:
// - Returns exactly one string.
// - Emits no response, trace, or outbound message.
// - Returns `nav` when non-empty after trim; otherwise returns `raw`.

func navPathOrRaw(nav, raw string) string {
	if strings.TrimSpace(nav) != "" {
		return nav
	}
	return raw
}

// ensureWithinDir
//
// Functional role (Brique DSL):
// - >sequence:
//   - validate non-empty root and target paths
//   - compute absolute root and target paths
//   - derive the relative path from root to target
//   - reject targets that escape the root directory
//   - return scope validation result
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
// - rootDir, targetPath string.
//
// Outputs:
// - returns (bool, error).
//
// Contract:
// - Returns exactly one `(bool, error)` pair.
// - Emits no response, trace, or outbound message.
// - Reports scope-validation failure via the returned `error`; callers convert it to circulation response semantics.

func ensureWithinDir(rootDir, targetPath string) (bool, error) {
	if strings.TrimSpace(rootDir) == "" || strings.TrimSpace(targetPath) == "" {
		return false, fmt.Errorf("empty root or target")
	}
	rootAbs, err := filepath.Abs(rootDir)
	if err != nil {
		return false, err
	}
	tAbs, err := filepath.Abs(targetPath)
	if err != nil {
		return false, err
	}
	rel, err := filepath.Rel(rootAbs, tAbs)
	if err != nil {
		return false, err
	}
	rel = filepath.ToSlash(rel)
	if rel == "." {
		return true, nil
	}
	if strings.HasPrefix(rel, "../") || rel == ".." {
		return false, fmt.Errorf("path escapes context root")
	}
	return true, nil
}

// anyToInt64
//
// Functional role (Brique DSL):
// - >sequence:
//   - inspect the dynamic type of the input value
//   - convert supported numeric-like values to `int64`
//   - reject unsupported values and oversized `uint64`
//   - return converted value and conversion success flag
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
// - v any.
//
// Outputs:
// - returns (int64, bool).
//
// Contract:
// - Returns exactly one `(int64, bool)` pair.
// - Emits no response, trace, or outbound message.
// - Returns `0`, `false` when conversion is not supported.

func anyToInt64(v any) (int64, bool) {
	switch x := v.(type) {
	case int:
		return int64(x), true
	case int8:
		return int64(x), true
	case int16:
		return int64(x), true
	case int32:
		return int64(x), true
	case int64:
		return x, true
	case uint:
		return int64(x), true
	case uint8:
		return int64(x), true
	case uint16:
		return int64(x), true
	case uint32:
		return int64(x), true
	case uint64:
		// best-effort safe cast
		if x > uint64(^uint64(0)>>1) {
			return 0, false
		}
		return int64(x), true
	case float32:
		return int64(x), true
	case float64:
		return int64(x), true
	case json.Number:
		i, err := x.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}
