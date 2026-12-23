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

// reflexive/reflexive_edit.go
//
// Edition capabilities (Reflexive):
// - edit.patch_meaning
// - edit.delete
// - edit.create
// - edit.duplicate
// - edit.get_element_template
//
// Design constraints (from project docs):
// - Context-bound scope only (ctxDir is authoritative scope root).
// - No cross-context orchestration here (Comm does that).
// - Matter + Structure meaning/lifecycle are owned by MatterLoop:
//   - Reflexive MUST refuse edit.* and read.meaning for matter/structure.
//   - Reflexive MAY list matter/structure in read.structure (handled elsewhere).
// - For edit.patch_meaning: UI sends ONLY top-level sections among:
//     brique | objective | functional | subjective
//   Reflexive merges by REPLACING those sections in the current meaning document.
//   engine writes atomically (no patch DSL needed for this capability).
//
// NOTE: This file defines handlers, request/response shapes, and shared helpers.
// You still need to wire these caps in buildCapTable() in reflexive_loop.go:
//   "edit.patch_meaning"       -> (*ReflexiveLoop).capEditPatchMeaning
//   "edit.delete"              -> (*ReflexiveLoop).capEditDelete
//   "edit.create"              -> (*ReflexiveLoop).capEditCreate
//   "edit.duplicate"           -> (*ReflexiveLoop).capEditDuplicate
//   "edit.get_element_template"-> (*ReflexiveLoop).capEditGetElementTemplate

import (
	"encoding/json"
	"fmt"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
	"brique_engine/engine/template"
)

// loadTemplateBytes
//
// Functional role (Brique DSL):
// - >sequence:
//   - trim template name
//   - validate non-empty template identifier
//   - read embedded template bytes from template filesystem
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
// - reads embedded template bytes from `template.FS`.
//
// Inputs:
// - templateName string.
//
//
// Outputs:
// - returns ([]byte, error).
//
//
// Contract:
// - Returns exactly one `([]byte, error)` pair.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func loadTemplateBytes(templateName string) ([]byte, error) {
	name := strings.TrimSpace(templateName)
	if name == "" {
		return nil, fmt.Errorf("template name is empty")
	}
	// templateName is expected like: "context.json", "capacity.json", "message.json", etc.
	b, err := template.FS.ReadFile(name)
	if err != nil {
		return nil, fmt.Errorf("template read failed: %s: %w", name, err)
	}
	return b, nil
}

// templateFilenameForType
//
// Functional role (Brique DSL):
// - >sequence:
//   - trim the logical item type
//   - append `.json`
//   - return the template filename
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
// - t string.
//
//
// Outputs:
// - returns string.
//
//
// Contract:
// - Returns exactly one string.
// - Emits no response, trace, or outbound message.
// - Trims surrounding spaces from the type before appending `.json`.

func templateFilenameForType(t string) string {
	// Template files are named like:
	//   <type><descriptorExt>
	// Example:
	//   capacity.json
	//   context.json
	//   schema.json
	//   document.json
	// plus message/intention/response templates.
	//
	// Descriptor ext is always ".json" in your conventions.
	return strings.TrimSpace(t) + ".json"
}

// -----------------------------
// Request shapes
// -----------------------------

type editItem struct {
	Type       string // required (capacity|context|schema|document|...)
	Name       string // for create/delete/patch
	SourceName string // for duplicate
	TargetName string // for duplicate
	// DestinationCtxID is an absolute context path (e.g. "/root/app_test") naming
	// the context that should receive the duplicate. For edit.duplicate only;
	// defaults to the addressed context when empty.
	DestinationCtxID string
	// For edit.patch_meaning: Patch is treated as a SECTION MERGE object (only 4 known sections).
	// For edit.duplicate: Patch is NOT supported (UI duplicates then calls edit.patch_meaning).
	Patch         any
	PatchJSON     string
	SemanticPatch any
	// SemanticPatchJSON is semantic_patch serialized as a JSON string: parsed here, it keeps the key order of every
	// operation value, which a decoded object cannot (edit.patch_meaning).
	SemanticPatchJSON string
	Content           map[string]any // for create: meaning json (no document content here)
	ContentJSON       string
	ResourceProfile   any
}

// parseItems
//
// Functional role (Brique DSL):
// - >sequence:
//   - read `params.items`
//   - coerce each item object into normalized editItem fields
//   - trim string identifiers and preserve patch/content payloads
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - params keys consumed directly:
//   - `circulation.KeyItems`
// - item object keys consumed directly:
//   - `circulation.KeyType`
//   - `circulation.KeyName`
//   - `circulation.KeySourceName`
//   - `circulation.KeyTargetName`
//   - `circulation.KeyPatch`
//   - `circulation.KeyContent`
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
// - allocates the returned `[]editItem`.
//
// Inputs:
// - params map[string]any.
//
//
// Outputs:
// - returns ([]editItem, error).
//
//
// Contract:
// - Returns exactly one `([]editItem, error)` pair.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func parseItems(params map[string]any) ([]editItem, error) {
	raw, ok := params[circulation.KeyItems].([]any)
	if !ok || len(raw) == 0 {
		return nil, fmt.Errorf("params.items is required")
	}

	out := make([]editItem, 0, len(raw))
	for _, it := range raw {
		m, _ := it.(map[string]any)
		if m == nil {
			continue
		}
		e := editItem{}
		if v, ok := m[circulation.KeyType].(string); ok {
			e.Type = strings.TrimSpace(strings.ToLower(v))
		}
		// A name is the element's stored name: folded to lowercase (shared.ElementName), whatever case the caller wrote.
		if v, ok := m[circulation.KeyName].(string); ok {
			e.Name = shared.FoldElementName(v)
		}
		if v, ok := m[circulation.KeySourceName].(string); ok {
			e.SourceName = shared.FoldElementName(v)
		}
		if v, ok := m[circulation.KeyTargetName].(string); ok {
			e.TargetName = shared.FoldElementName(v)
		}
		if v, ok := m[circulation.KeyDestinationCtxId].(string); ok {
			e.DestinationCtxID = strings.TrimSpace(v)
		}
		if v, ok := m[circulation.KeyPatch]; ok {
			e.Patch = v
		}
		if v, ok := m[circulation.KeyPatchJSON].(string); ok {
			e.PatchJSON = v
		}
		if v, ok := m[circulation.KeySemanticPatch]; ok {
			e.SemanticPatch = v
		}
		if v, ok := m[circulation.KeySemanticPatchJSON].(string); ok {
			e.SemanticPatchJSON = v
		}
		if v, ok := m[circulation.KeyContent].(map[string]any); ok {
			e.Content = v
		}
		if v, ok := m[circulation.KeyContentJSON].(string); ok {
			e.ContentJSON = v
		}
		e.ResourceProfile = m[contextResourceProfileKey]
		out = append(out, e)
	}
	return out, nil
}

// normType
//
// Functional role (Brique DSL):
// - >sequence:
//   - trim surrounding whitespace from the item type
//   - lowercase the normalized type
//   - return the normalized type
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
// - t string.
//
//
// Outputs:
// - returns string.
//
//
// Contract:
// - Returns exactly one string.
// - Emits no response, trace, or outbound message.

func normType(t string) string { return strings.TrimSpace(strings.ToLower(t)) }

// validateSupportedEditType
//
// Functional role (Brique DSL):
// - >sequence:
//   - normalize incoming item type
//   - admit supported reflexive-owned types
//   - refuse matter/structure as matter-loop-owned
//   - reject unsupported types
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
// - t string.
//
//
// Outputs:
// - returns (string, error).
//
//
// Contract:
// - Returns exactly one `(string, error)` pair.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.

func validateSupportedEditType(t string) (string, error) {
	t = normType(t)
	switch t {
	case circulation.ValueContext,
		circulation.ValueCapacity,
		circulation.ValueSchema,
		circulation.ValueDocument:
		return t, nil
	case circulation.ValueMatter, circulation.ValueStructure:
		return t, fmt.Errorf("%s is owned by matter loop", t)
	default:
		return t, fmt.Errorf("unsupported type %q", t)
	}
}

// editOK
//
// Functional role (Brique DSL):
// - >sequence:
//   - allocate a result map when needed
//   - mark the item payload with `ok=true`
//   - return the result payload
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
// - may mutate the provided `fields` map.
// - may allocate a result map when `fields` is nil.
//
// Inputs:
// - fields map[string]any.
//
//
// Outputs:
// - returns map[string]any.
//
//
// Contract:
// - Returns exactly one `map[string]any`.
// - Emits no response, trace, or outbound message.
// - Mutates or allocates the result map and sets `circulation.KeyOK = true`.

func editOK(fields map[string]any) map[string]any {
	if fields == nil {
		fields = map[string]any{}
	}
	fields[circulation.KeyOK] = true
	return fields
}

// editErr
//
// Functional role (Brique DSL):
// - >sequence:
//   - allocate a result map when needed
//   - mark the item payload with `ok=false`
//   - attach the normalized nested error object
//   - return the result payload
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
// - may mutate the provided `fields` map.
// - may allocate a result map when `fields` is nil.
//
// Inputs:
// - fields map[string]any, code, msg string, details map[string]any.
//
//
// Outputs:
// - returns map[string]any.
//
//
// Contract:
// - Returns exactly one `map[string]any`.
// - Emits no response, trace, or outbound message.
// - Mutates or allocates the result map, sets `ok=false`, and writes `error.{code,message,details}`.

func editErr(fields map[string]any, code, msg string, details map[string]any) map[string]any {
	if fields == nil {
		fields = map[string]any{}
	}
	fields[circulation.KeyOK] = false
	fields[circulation.KeyError] = map[string]any{
		circulation.KeyCode:    code,
		circulation.KeyMessage: msg,
		circulation.KeyDetails: details,
	}
	return fields
}

// capEditGetElementTemplate
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/edit.get_element_template.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *ReflexiveLoop) capEditGetElementTemplate(msg circulation.Message) {
	in := msg.Intention
	if in.Params == nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonMissingParams},
			"params.item_type is required"))
		return
	}
	itemType, _ := in.Params[circulation.KeyItemType].(string)
	itemType = normType(itemType)
	if itemType == "" {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonMissingItemType},
			"params.item_type is required"))
		return
	}

	// Allow both element templates + message/intention/response templates.
	// Element types (edit-supported): context, capacity, schema, document, matter, structure.
	// Special templates: message, intention, response (as per your note).
	allowed := map[string]bool{
		circulation.ValueContext:   true,
		circulation.ValueCapacity:  true,
		circulation.ValueSchema:    true,
		circulation.ValueDocument:  true,
		circulation.ValueMatter:    true,
		circulation.ValueStructure: true,
		circulation.ValueMessage:   true,
		circulation.ValueIntention: true,
		circulation.ValueResponse:  true,
	}
	if !allowed[itemType] {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonUnsupportedItemType, circulation.KeyType: itemType},
			"unsupported item_type"))
		return
	}

	fn := templateFilenameForType(itemType)
	profileValue := in.Params[contextResourceProfileKey]
	profile, profileErr := contextProfileIndex(profileValue)
	if profileErr != nil || (profileValue != nil && itemType != circulation.ValueContext) {
		l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: "invalid_resource_profile"},
			"resource_profile must be light, standard, or intensive and applies only to context templates"))
		return
	}
	b, err := loadTemplateBytes(fn)
	if err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration,
			map[string]any{circulation.KeyReason: circulation.ValueReasonTemplateLoadFailed, circulation.KeyTemplate: fn},
			err.Error()))
		return
	}

	// Return parsed json (so UI can edit structured); raw bytes only when requested.
	includeRaw, _ := in.Params[circulation.KeyIncludeRaw].(bool)

	if itemType == circulation.ValueContext {
		descriptor, err := parseOrderedJSON(b)
		if err != nil {
			l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration,
				map[string]any{circulation.KeyReason: circulation.ValueReasonTemplateLoadFailed, circulation.KeyTemplate: fn}, err.Error()))
			return
		}
		applyContextProfile(descriptor, profile)
		b, err = marshalOrderedJSON(descriptor)
		if err != nil {
			l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration,
				map[string]any{circulation.KeyReason: circulation.ValueReasonTemplateLoadFailed, circulation.KeyTemplate: fn}, err.Error()))
			return
		}
	}
	var obj map[string]any
	if err := json.Unmarshal(b, &obj); err != nil {
		l.emitResponseError(errorResp(in, circulation.ValueCodeConfiguration,
			map[string]any{circulation.KeyReason: circulation.ValueReasonTemplateLoadFailed, circulation.KeyTemplate: fn}, err.Error()))
		return
	}

	payload := map[string]any{
		circulation.KeyElementKind: itemType,
		circulation.KeyTemplate:    obj,
	}
	if itemType == circulation.ValueContext {
		payload["resource_profiles"] = append([]string(nil), contextProfileNames[:]...)
		payload["resource_profile"] = contextProfileNames[profile]
	}
	if includeRaw {
		payload[circulation.KeyDescriptorJSON] = string(b)
	}

	// For capacity: bundle the DSL operator reference alongside the main template.
	if itemType == circulation.ValueCapacity {
		if dslBytes, dslErr := loadTemplateBytes("capacity.dsl.reference.json"); dslErr == nil {
			var dslObj map[string]any
			_ = json.Unmarshal(dslBytes, &dslObj)
			payload["dsl_reference"] = dslObj
			if includeRaw {
				payload["dsl_reference_json"] = string(dslBytes)
			}
		}
	}

	l.emitResponseOK(in, payload)
}

// notifyIfEdited tells the root that descriptors changed when at least one item
// of an edit.* request succeeded, so the projection can follow immediately.
// With precise set, it names each element that was written; otherwise (and for
// contexts, whose effects reach beyond one file) the root does a regular pass.
func (l *ReflexiveLoop) notifyIfEdited(results []map[string]any, precise bool) {
	var hints []junction.ProjectionHint
	changed := false
	for _, r := range results {
		if ok, _ := r[circulation.KeyOK].(bool); !ok {
			continue
		}
		changed = true
		t, _ := r[circulation.KeyType].(string)
		name, _ := r[circulation.KeyName].(string)
		if !precise || name == "" || t == circulation.ValueContext || l.frame == nil {
			l.notifyProjectionChange() // cannot say what: regular pass
			return
		}
		hints = append(hints, junction.ProjectionHint{CtxID: l.frame.CtxId, ElementType: t, Name: name})
	}
	if changed {
		l.notifyProjectionChange(hints...)
	}
}
