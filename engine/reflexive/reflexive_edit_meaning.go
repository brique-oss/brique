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
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/shared"
)

// validateMeaningInvariants
//
// Functional role (Brique DSL):
// - validate minimal meaning invariants before write:
//   - `brique` section must be an object when present
//   - `brique.kind` must match item type when present, except capacities
//     where kind names the execution style (`dsl|compiled|interpreted`)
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
// - itemType string, doc map[string]any.
//
//
// Outputs:
// - returns error.
//
//
// Contract:
// - Returns exactly one `error`.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func validateMeaningInvariants(itemType string, doc map[string]any) error {
	if doc == nil {
		return fmt.Errorf("nil meaning")
	}
	// If brique exists, it must be an object.
	if v, ok := doc[circulation.KeyBrique]; ok && v != nil {
		if _, ok := v.(map[string]any); !ok {
			return fmt.Errorf("brique must be an object")
		}
	}
	// Best-effort: if brique.kind exists, it must match the element type.
	// Capacity descriptors use brique.kind for execution style, not element type.
	if syn, _ := doc[circulation.KeyBrique].(map[string]any); syn != nil {
		if k, ok := syn[circulation.KeyKind].(string); ok && strings.TrimSpace(k) != "" {
			if !isValidBriqueKindForEditType(itemType, k) {
				return fmt.Errorf("brique.kind mismatch (got %q, expected %q)", k, itemType)
			}
		}
	}
	return nil
}

func isValidBriqueKindForEditType(itemType, kind string) bool {
	itemType = normType(itemType)
	kind = normType(kind)
	if itemType == circulation.ValueCapacity {
		return kind == circulation.ValueCapacity ||
			kind == configuration.ValueConfigStyleDSL ||
			kind == configuration.ValueConfigStyleCompiled ||
			kind == configuration.ValueConfigStyleInterpreted
	}
	return kind == itemType
}

// asMap
//
// Functional role (Brique DSL):
// - >sequence:
//   - >if the input is already a non-nil `map[string]any`: return it
//   - marshal the value to JSON
//   - unmarshal the JSON bytes into a map
//   - return the coerced map or an error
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
// - allocates the returned map when coercion succeeds through JSON round-trip.
//
// Inputs:
// - v any.
//
//
// Outputs:
// - returns (map[string]any, error).
//
//
// Contract:
// - Returns exactly one `(map[string]any, error)` pair.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func asMap(v any) (map[string]any, error) {
	if v == nil {
		return nil, fmt.Errorf("nil")
	}
	if m, ok := v.(map[string]any); ok && m != nil {
		return m, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		return nil, fmt.Errorf("not an object")
	}
	return m, nil
}

var allowedMeaningSections = map[string]bool{
	circulation.KeyBrique:       true,
	circulation.ValueObjective:  true,
	circulation.ValueFunctional: true,
	circulation.ValueSubjective: true,
}

// isAllowedMeaningSection
//
// Functional role (Brique DSL):
// - >sequence:
//   - look up the requested section key in the allow-list
//   - return whether the section is patchable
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
// - k string.
//
//
// Outputs:
// - returns bool.
//
//
// Contract:
// - Returns exactly one boolean.
// - Emits no response, trace, or outbound message.

func isAllowedMeaningSection(k string) bool { return allowedMeaningSections[k] }

// parseSectionPatch
//
// Functional role (Brique DSL):
// - >sequence:
//   - require non-nil patch payload
//   - coerce patch to object
//   - admit only allowed top-level sections
//   - validate each section value as object or null
//   - require at least one allowed section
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
// - allocates the returned patch map when parsing succeeds.
//
// Inputs:
// - it editItem.
//
//
// Outputs:
// - returns (map[string]any, error).
//
//
// Contract:
// - Returns exactly one `(map[string]any, error)` pair.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func parseSectionPatch(it editItem) (map[string]any, error) {
	if it.Patch == nil {
		return nil, fmt.Errorf("missing patch")
	}
	p, err := asMap(it.Patch)
	if err != nil {
		return nil, fmt.Errorf("patch must be an object")
	}

	// Strict: no extra keys + at least one allowed section.
	hasAllowed := false
	for k, v := range p {
		if !isAllowedMeaningSection(k) {
			return nil, fmt.Errorf("unknown top-level section %q (only brique|objective|functional|subjective allowed)", k)
		}
		hasAllowed = true

		// validate section value: object or null
		if v == nil {
			continue
		}
		if _, ok := v.(map[string]any); ok {
			continue
		}
		// Allow coercion for json-y values (e.g. map[string]interface{} already ok; structs, etc.)
		if _, err := asMap(v); err != nil {
			return nil, fmt.Errorf("section %q must be an object (or null)", k)
		}
	}
	if !hasAllowed {
		return nil, fmt.Errorf("patch must include at least one section among brique|objective|functional|subjective")
	}
	return p, nil
}

func applyOrderedSemanticPatch(doc *orderedJSONValue, raw any) (*orderedJSONValue, error) {
	patch, err := shared.ParseSemanticPatch(raw)
	if err != nil {
		return nil, err
	}
	return applyParsedSemanticPatch(doc, patch)
}

// applyOrderedSemanticPatchJSON applies a semantic patch parsed in order: the shared parser validates its shape, and
// every operation value is then the ordered value the caller wrote, so its keys keep their order at every depth.
func applyOrderedSemanticPatchJSON(doc *orderedJSONValue, raw *orderedJSONValue) (*orderedJSONValue, error) {
	patch, err := shared.ParseSemanticPatch(raw.toAny())
	if err != nil {
		return nil, err
	}
	// The parser reads operations, or else the legacy add then remove lists, in this order.
	var items []*orderedJSONValue
	if operations, ok := raw.get("operations"); ok {
		items = operations.array
	} else {
		for _, legacy := range []string{"add", "remove"} {
			if list, ok := raw.get(legacy); ok {
				items = append(items, list.array...)
			}
		}
	}
	if len(items) != len(patch.Operations) {
		return nil, fmt.Errorf("semantic patch operations could not be matched to their ordered values")
	}
	for index, item := range items {
		if value, ok := item.get("value"); ok {
			patch.Operations[index].Value = value
		}
	}
	return applyParsedSemanticPatch(doc, patch)
}

func applyParsedSemanticPatch(doc *orderedJSONValue, patch shared.SemanticPatch) (*orderedJSONValue, error) {
	result, err := shared.ApplySemanticPatch(doc, patch, semanticMeaningPatchOptions())
	if err != nil {
		return nil, err
	}
	ordered, ok := result.(*orderedJSONValue)
	if !ok {
		return nil, fmt.Errorf("semantic patch result root is not ordered json")
	}
	return ordered, nil
}

func semanticMeaningPatchOptions() shared.SemanticPatchOptions {
	roots := map[string]bool{
		circulation.KeyBrique:     true,
		circulation.KeyObjective:  true,
		circulation.KeyFunctional: true,
		circulation.KeySubjective: true,
	}
	return shared.SemanticPatchOptions{AllowedRoots: roots, ProtectedRoots: roots, CreateObjects: true}
}

// capEditPatchMeaning
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/edit.patch_meaning.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *ReflexiveLoop) capEditPatchMeaning(msg circulation.Message) {
	defer l.lockContentEdit()()
	in := msg.Intention
	if in.Params == nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonMissingParams},
			"params.items is required"))
		return
	}
	items, err := parseItems(in.Params)
	if err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidParams},
			err.Error()))
		return
	}

	results := make([]map[string]any, 0, len(items))
	for _, it := range items {
		t, terr := validateSupportedEditType(it.Type)
		name := strings.TrimSpace(it.Name)

		base := map[string]any{
			circulation.KeyType: t,
			circulation.KeyName: name,
		}

		if terr != nil {
			// matter/structure refused; unknown invalid
			code := circulation.ValueCodeInvalid
			if t == circulation.ValueMatter || t == circulation.ValueStructure {
				code = circulation.ValueCodeRefused
			}
			results = append(results, editErr(base, code, terr.Error(), map[string]any{circulation.KeyReason: "unsupported_type"}))
			continue
		}
		if t != circulation.ValueContext && name == "" {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, "name is required", map[string]any{circulation.KeyReason: "missing_name"}))
			continue
		}

		abs, _, perr := meaningPathFor(l.frame.ContextDir, t, name)
		if perr != nil {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, perr.Error(), map[string]any{circulation.KeyReason: "resolve_failed"}))
			continue
		}
		if ok, e := ensureWithinDir(l.frame.ContextDir, abs); e != nil || !ok {
			results = append(results, editErr(base, circulation.ValueCodeRefused, "scope violation", map[string]any{circulation.KeyReason: "scope_violation"}))
			continue
		}
		unlockEdit := l.lockEditPath(abs)

		if _, statErr := os.Stat(abs); statErr != nil {
			code := circulation.ValueCodeNotFound
			if !os.IsNotExist(statErr) {
				code = circulation.ValueCodeReadFail
			}
			results = append(results, editErr(base, code, statErr.Error(), map[string]any{circulation.KeyReason: "not_found"}))
			unlockEdit()
			continue
		}

		// Load current meaning as source of truth
		bCur, rerr := os.ReadFile(abs)
		if rerr != nil {
			code := circulation.ValueCodeNotFound
			if !os.IsNotExist(rerr) {
				code = circulation.ValueCodeReadFail
			}
			results = append(results, editErr(base, code, rerr.Error(), map[string]any{circulation.KeyReason: "read_failed"}))
			unlockEdit()
			continue
		}
		curOrdered, err := parseOrderedJSON(bCur)
		if err != nil || curOrdered == nil || curOrdered.kind != 'o' {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, "invalid json", map[string]any{circulation.KeyReason: "invalid_json"}))
			unlockEdit()
			continue
		}

		if it.PatchJSON != "" {
			parsedPatch, perr := parseOrderedJSON([]byte(it.PatchJSON))
			if perr != nil {
				msg, details := jsonParseErrorDetail(perr, it.PatchJSON)
				results = append(results, editErr(base, circulation.ValueCodeInvalid, msg, details))
				unlockEdit()
				continue
			}
			if parsedPatch.kind != 'o' {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, "patch_json must be a json object (top-level value is not an object)", map[string]any{circulation.KeyReason: "invalid_payload"}))
				unlockEdit()
				continue
			}
			it.Patch = parsedPatch.toAny()
		}
		// semantic_patch_json is authoritative over semantic_patch, as patch_json is over patch: parsed here, it keeps
		// the caller's key order inside every operation value.
		var semanticOrdered *orderedJSONValue
		if it.SemanticPatchJSON != "" {
			parsedSemantic, perr := parseOrderedJSON([]byte(it.SemanticPatchJSON))
			if perr != nil {
				msg, details := jsonParseErrorDetail(perr, it.SemanticPatchJSON)
				results = append(results, editErr(base, circulation.ValueCodeInvalid, msg, details))
				unlockEdit()
				continue
			}
			if parsedSemantic.kind != 'o' {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, "semantic_patch_json must be a json object (top-level value is not an object)", map[string]any{circulation.KeyReason: "invalid_payload"}))
				unlockEdit()
				continue
			}
			semanticOrdered = parsedSemantic
		}
		if it.Patch == nil && it.SemanticPatch == nil && semanticOrdered == nil {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, "missing patch, semantic_patch or semantic_patch_json", map[string]any{circulation.KeyReason: "invalid_payload"}))
			unlockEdit()
			continue
		}

		if it.Patch != nil {
			patch, derr := parseSectionPatch(it)
			if derr != nil {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, derr.Error(), map[string]any{circulation.KeyReason: "invalid_payload"}))
				unlockEdit()
				continue
			}
			orderedPatch, derr := orderedJSONForRequest(it.PatchJSON, patch)
			if derr != nil {
				msg, details := jsonParseErrorDetail(derr, it.PatchJSON)
				results = append(results, editErr(base, circulation.ValueCodeInvalid, msg, details))
				unlockEdit()
				continue
			}
			if orderedPatch.kind != 'o' {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, "patch must be a json object (top-level value is not an object)", map[string]any{circulation.KeyReason: "invalid_payload"}))
				unlockEdit()
				continue
			}

			// Apply patch: merge by REPLACING provided sections only (no other keys exist by contract).
			for _, entry := range orderedPatch.object {
				if !isAllowedMeaningSection(entry.key) {
					continue
				}
				curOrdered.set(entry.key, entry.value)
			}
		}

		if semanticOrdered != nil || it.SemanticPatch != nil {
			var patched *orderedJSONValue
			var serr error
			if semanticOrdered != nil {
				patched, serr = applyOrderedSemanticPatchJSON(curOrdered, semanticOrdered)
			} else {
				patched, serr = applyOrderedSemanticPatch(curOrdered, it.SemanticPatch)
			}
			if serr != nil {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, serr.Error(), map[string]any{circulation.KeyReason: "invalid_payload"}))
				unlockEdit()
				continue
			}
			curOrdered = patched
		}

		cur, _ := curOrdered.toAny().(map[string]any)
		if ivErr := validateMeaningInvariants(t, cur); ivErr != nil {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, ivErr.Error(), map[string]any{circulation.KeyReason: "invariants_failed"}))
			unlockEdit()
			continue
		}

		if werr := atomicWriteOrderedJSON(abs, curOrdered); werr != nil {
			results = append(results, editErr(
				base,
				circulation.ValueCodeInternal,
				werr.Error(),
				map[string]any{circulation.KeyReason: "write_failed"},
			))
			unlockEdit()
			continue
		}

		results = append(results, editOK(base))
		unlockEdit()
		continue
	}

	l.notifyIfEdited(results, true)
	l.emitResponseOK(in, map[string]any{
		circulation.KeyResult: results,
	})
}
