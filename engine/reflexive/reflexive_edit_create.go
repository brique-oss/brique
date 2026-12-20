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
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/shared"
)

// capEditDelete
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/edit.delete.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *ReflexiveLoop) capEditDelete(msg circulation.Message) {
	defer l.lockStructuralEdit()()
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
			code := circulation.ValueCodeInvalid
			if t == circulation.ValueMatter || t == circulation.ValueStructure {
				code = circulation.ValueCodeRefused
			}
			results = append(results, editErr(base, code, terr.Error(), map[string]any{circulation.KeyReason: "unsupported_type"}))
			continue
		}

		// Context delete = delete whole child context directory tree.
		if t == circulation.ValueContext {
			if name == "" || name == "." {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, "context delete requires a child context name", map[string]any{circulation.KeyReason: "missing_name"}))
				continue
			}
			childDir, cerr := contextChildDir(l.frame.ContextDir, name)
			if cerr != nil {
				results = append(results, editErr(base, circulation.ValueCodeNotFound, cerr.Error(), map[string]any{circulation.KeyReason: "not_found"}))
				continue
			}
			if ok, e := ensureWithinDir(l.frame.ContextDir, childDir); e != nil || !ok {
				results = append(results, editErr(base, circulation.ValueCodeRefused, "scope violation", map[string]any{circulation.KeyReason: "scope_violation"}))
				continue
			}
			if l.externalRequestMissing(in, childDir) {
				results = append(results, editErr(base, circulation.ValueCodeNotFound, "not found", map[string]any{circulation.KeyReason: "not_found"}))
				continue
			}
			if derr := removeAllIfExists(childDir); derr != nil {
				results = append(results, editErr(base, circulation.ValueCodeInternal, derr.Error(), map[string]any{circulation.KeyReason: "delete_failed"}))
				continue
			}
			if uerr := l.updateParentChildListLocked(l.frame.ContextDir, name, false); uerr != nil {
				results = append(results, editErr(base, circulation.ValueCodeInternal, uerr.Error(), map[string]any{circulation.KeyReason: "parent_update_failed"}))
				continue
			}
			results = append(results, editOK(base))
			continue
		}

		absMeaning, _, perr := meaningPathFor(l.frame.ContextDir, t, name)
		if perr != nil {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, perr.Error(), map[string]any{circulation.KeyReason: "resolve_failed"}))
			continue
		}
		if ok, e := ensureWithinDir(l.frame.ContextDir, absMeaning); e != nil || !ok {
			results = append(results, editErr(base, circulation.ValueCodeRefused, "scope violation", map[string]any{circulation.KeyReason: "scope_violation"}))
			continue
		}

		if l.externalRequestMissing(in, absMeaning) {
			// Deleting what is not there is "not found" for an external caller, the
			// same answer as for what it may not touch (the local call stays idempotent).
			results = append(results, editErr(base, circulation.ValueCodeNotFound, "not found", map[string]any{circulation.KeyReason: "not_found"}))
			continue
		}

		// Special: document deletion = meaning + local file (if local)
		if t == circulation.ValueDocument {
			// best-effort load meaning to decide local file
			var meaning map[string]any
			if b, err := os.ReadFile(absMeaning); err == nil {
				_ = json.Unmarshal(b, &meaning)
			}
			_, absDoc, isLocal, derr := docLocalPathFromMeaning(l.frame.ContextDir, name, meaning)
			if derr != nil && meaning != nil {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, derr.Error(), map[string]any{circulation.KeyReason: "invalid_doc_path"}))
				continue
			}
			// delete meaning first, then file (or reverse? doesn't matter; keep deterministic)
			if err := removeAllIfExists(absMeaning); err != nil {
				code := circulation.ValueCodeInternal
				if os.IsNotExist(err) {
					code = circulation.ValueCodeNotFound
				}
				results = append(results, editErr(base, code, err.Error(), map[string]any{circulation.KeyReason: "delete_failed"}))
				continue
			}
			if isLocal && absDoc != "" {
				// Only delete if under ctxDir
				if ok, e := ensureWithinDir(l.frame.ContextDir, absDoc); e == nil && ok {
					_ = removeAllIfExists(absDoc)
				}
			}
			results = append(results, editOK(base))
			continue
		}

		// Standard: delete meaning file
		if err := removeAllIfExists(absMeaning); err != nil {
			code := circulation.ValueCodeInternal
			if os.IsNotExist(err) {
				code = circulation.ValueCodeNotFound
			}
			results = append(results, editErr(base, code, err.Error(), map[string]any{circulation.KeyReason: "delete_failed"}))
			continue
		}
		results = append(results, editOK(base))
	}

	l.notifyIfEdited(results, true)
	l.emitResponseOK(in, map[string]any{
		circulation.KeyResult: results,
	})
}

// capEditCreate
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/edit.create.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *ReflexiveLoop) capEditCreate(msg circulation.Message) {
	defer l.lockStructuralEdit()()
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
		// item-scoped vars (avoid bleed across items)
		var (
			absMeaning     string
			perr           error
			meaning        map[string]any
			meaningOrdered *orderedJSONValue
		)
		t, terr := validateSupportedEditType(it.Type)
		name := strings.TrimSpace(it.Name)

		base := map[string]any{
			circulation.KeyType: t,
			circulation.KeyName: name,
		}

		if terr != nil {
			code := circulation.ValueCodeInvalid
			if t == circulation.ValueMatter || t == circulation.ValueStructure {
				code = circulation.ValueCodeRefused
			}
			results = append(results, editErr(base, code, terr.Error(), map[string]any{circulation.KeyReason: "unsupported_type"}))
			continue
		}

		profile, profileErr := contextProfileIndex(it.ResourceProfile)
		if profileErr != nil || (it.ResourceProfile != nil && t != circulation.ValueContext) {
			results = append(results, editErr(base, circulation.ValueCodeInvalid,
				"resource_profile must be light, standard, or intensive and applies only to context creation",
				map[string]any{circulation.KeyReason: "invalid_resource_profile"}))
			continue
		}

		// Context create = create child context tree: <ctxDir>/<name>/{context.json, document/, capacity/, schema/, matter/, structure/}
		if t == circulation.ValueContext {
			if name == "" {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, "context create requires a child context name", map[string]any{circulation.KeyReason: "missing_name"}))
				continue
			}
			if strings.Contains(name, "/") || strings.Contains(name, "\\") {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, "context name must be a single segment", map[string]any{circulation.KeyReason: "invalid_name"}))
				continue
			}
			if nerr := shared.ValidContextName(name); nerr != nil {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, nerr.Error(), map[string]any{circulation.KeyReason: "invalid_name"}))
				continue
			}
			childDir := filepath.Join(l.frame.ContextDir, name)
			if ok, e := ensureWithinDir(l.frame.ContextDir, childDir); e != nil || !ok {
				results = append(results, editErr(base, circulation.ValueCodeRefused, "scope violation", map[string]any{circulation.KeyReason: "scope_violation"}))
				continue
			}
			if _, err := os.Stat(childDir); err == nil {
				results = append(results, editErr(base, circulation.ValueCodeConflict, "target already exists", map[string]any{circulation.KeyReason: "exists"}))
				continue
			}
			// mkdir tree
			if err := os.MkdirAll(childDir, 0o755); err != nil {
				results = append(results, editErr(base, circulation.ValueCodeInternal, err.Error(), map[string]any{circulation.KeyReason: "mkdir_failed"}))
				continue
			}
			// required subdirs
			subdirs := []string{
				circulation.ValueDocument,
				circulation.ValueCapacity,
				circulation.ValueSchema,
				circulation.ValueMatter,
				circulation.ValueStructure,
			}
			for _, sd := range subdirs {
				if err := os.MkdirAll(filepath.Join(childDir, sd), 0o755); err != nil {
					results = append(results, editErr(base, circulation.ValueCodeInternal, err.Error(), map[string]any{circulation.KeyReason: "mkdir_failed", "dir": sd}))
					goto nextItem
				}
			}

			// context.json from template, unless provided content is present
			if it.Content != nil || it.ContentJSON != "" {
				meaningOrdered, err = orderedJSONForRequest(it.ContentJSON, it.Content)
				if err != nil {
					msg, details := jsonParseErrorDetail(err, it.ContentJSON)
					results = append(results, editErr(base, circulation.ValueCodeInvalid, msg, details))
					goto nextItem
				}
				if meaningOrdered.kind != 'o' {
					results = append(results, editErr(base, circulation.ValueCodeInvalid, "content must be a json object (top-level value is not an object)", map[string]any{circulation.KeyReason: "invalid_payload"}))
					goto nextItem
				}
				meaning, _ = meaningOrdered.toAny().(map[string]any)
			} else {
				tb, err := loadTemplateBytes(templateFilenameForType(circulation.ValueContext))
				if err != nil {
					results = append(results, editErr(base, circulation.ValueCodeConfiguration, err.Error(), map[string]any{circulation.KeyReason: "template_load_failed"}))
					goto nextItem
				}
				meaningOrdered, err = parseOrderedJSON(tb)
				if err != nil || meaningOrdered.kind != 'o' {
					results = append(results, editErr(base, circulation.ValueCodeConfiguration, "invalid context template", map[string]any{circulation.KeyReason: "template_invalid"}))
					goto nextItem
				}
				meaning, _ = meaningOrdered.toAny().(map[string]any)
			}

			// Default the template to light. An explicit descriptor retains
			// its own limits unless the caller also selects a profile.
			if it.ResourceProfile != nil || (it.Content == nil && it.ContentJSON == "") {
				applyContextProfile(meaningOrdered, profile)
			}
			// Context create must stamp the created child logical name explicitly.
			if syn, _ := meaning[circulation.KeyBrique].(map[string]any); syn != nil {
				syn[configuration.KeyContextName] = name
			}
			meaningOrdered.objectValue(circulation.KeyBrique).set(configuration.KeyContextName, orderedJSONFromAny(name))
			if err := atomicWriteOrderedJSON(filepath.Join(childDir, ContextDescriptorFilename), meaningOrdered); err != nil {
				results = append(results, editErr(base, circulation.ValueCodeInternal, err.Error(), map[string]any{circulation.KeyReason: "write_failed"}))
				goto nextItem
			}
			if err := l.updateParentChildListLocked(l.frame.ContextDir, name, true); err != nil {
				results = append(results, editErr(base, circulation.ValueCodeInternal, err.Error(), map[string]any{circulation.KeyReason: "parent_update_failed"}))
				goto nextItem
			}

			results = append(results, editOK(base))
			continue
		}

		// Non-context create: create meaning JSON (from provided content or template).
		if name == "" {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, "name is required", map[string]any{circulation.KeyReason: "missing_name"}))
			continue
		}
		absMeaning, _, perr = meaningPathFor(l.frame.ContextDir, t, name)
		if perr != nil {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, perr.Error(), map[string]any{circulation.KeyReason: "resolve_failed"}))
			continue
		}
		if ok, e := ensureWithinDir(l.frame.ContextDir, absMeaning); e != nil || !ok {
			results = append(results, editErr(base, circulation.ValueCodeRefused, "scope violation", map[string]any{circulation.KeyReason: "scope_violation"}))
			continue
		}
		if _, err := os.Stat(absMeaning); err == nil {
			results = append(results, editErr(base, circulation.ValueCodeConflict, "target already exists", map[string]any{circulation.KeyReason: "exists"}))
			continue
		}

		if it.Content != nil || it.ContentJSON != "" {
			meaningOrdered, err = orderedJSONForRequest(it.ContentJSON, it.Content)
			if err != nil {
				msg, details := jsonParseErrorDetail(err, it.ContentJSON)
				results = append(results, editErr(base, circulation.ValueCodeInvalid, msg, details))
				continue
			}
			if meaningOrdered.kind != 'o' {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, "content must be a json object (top-level value is not an object)", map[string]any{circulation.KeyReason: "invalid_payload"}))
				continue
			}
			meaning, _ = meaningOrdered.toAny().(map[string]any)
		} else {
			tb, err := loadTemplateBytes(templateFilenameForType(t))
			if err != nil {
				results = append(results, editErr(base, circulation.ValueCodeConfiguration, err.Error(), map[string]any{circulation.KeyReason: "template_load_failed"}))
				continue
			}
			meaningOrdered, err = parseOrderedJSON(tb)
			if err != nil || meaningOrdered.kind != 'o' {
				results = append(results, editErr(base, circulation.ValueCodeConfiguration, "invalid template json", map[string]any{circulation.KeyReason: "template_invalid"}))
				continue
			}
			meaning, _ = meaningOrdered.toAny().(map[string]any)
		}

		// Document special: create empty local file referenced by brique.file (always empty).
		if t == circulation.ValueDocument {
			// If template has neither brique.ref nor brique.file => deduce local by default.
			ensureDocumentLocalDefault(name, meaning)
			rel, abs, isLocal, derr := docLocalPathFromMeaning(l.frame.ContextDir, name, meaning)
			if derr != nil {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, derr.Error(), map[string]any{circulation.KeyReason: "invalid_doc_path"}))
				continue
			}
			if isLocal {
				// ensure meaning brique.file is set to rel deterministically
				syn, _ := meaning[circulation.KeyBrique].(map[string]any)
				if syn == nil {
					syn = map[string]any{}
					meaning[circulation.KeyBrique] = syn
				}
				syn[circulation.KeyFile] = rel
				meaningOrdered.objectValue(circulation.KeyBrique).set(circulation.KeyFile, orderedJSONFromAny(rel))

				if ok, e := ensureWithinDir(l.frame.ContextDir, abs); e != nil || !ok {
					results = append(results, editErr(base, circulation.ValueCodeInvalid, "invalid document local path", map[string]any{circulation.KeyReason: "invalid_doc_path"}))
					continue
				}
				// create empty file atomically (only if not exists; conflict otherwise)
				if _, err := os.Stat(abs); err == nil {
					results = append(results, editErr(base, circulation.ValueCodeConflict, "a file already exists at the document's target content path, but no descriptor is catalogued for it yet; remove or rename that file, or pick a different name, before retrying edit.create", map[string]any{circulation.KeyReason: "doc_exists"}))
					continue
				}
				if err := atomicWriteFile(abs, []byte{}, 0o644); err != nil {
					results = append(results, editErr(base, circulation.ValueCodeInternal, err.Error(), map[string]any{circulation.KeyReason: "doc_write_failed"}))
					continue
				}
			}
		}

		// Write meaning JSON
		if err := atomicWriteOrderedJSON(absMeaning, meaningOrdered); err != nil {
			results = append(results, editErr(base, circulation.ValueCodeInternal, err.Error(), map[string]any{circulation.KeyReason: "write_failed"}))
			continue
		}

		results = append(results, editOK(base))
		continue

	nextItem:
		// label target for goto
		continue
	}

	l.notifyIfEdited(results, true)
	l.emitResponseOK(in, map[string]any{
		circulation.KeyResult: results,
	})
}

// capEditDuplicate
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/edit.duplicate.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *ReflexiveLoop) capEditDuplicate(msg circulation.Message) {
	defer l.lockStructuralEdit()()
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
		src := strings.TrimSpace(it.SourceName)
		dst := strings.TrimSpace(it.TargetName)
		destCtxID := strings.TrimSpace(it.DestinationCtxID)

		base := map[string]any{
			circulation.KeyType:       t,
			circulation.KeySourceName: src,
			circulation.KeyTargetName: dst,
		}
		if destCtxID != "" {
			base[circulation.KeyDestinationCtxId] = destCtxID
		}

		if terr != nil {
			code := circulation.ValueCodeInvalid
			if t == circulation.ValueMatter || t == circulation.ValueStructure {
				code = circulation.ValueCodeRefused
			}
			results = append(results, editErr(base, code, terr.Error(), map[string]any{circulation.KeyReason: circulation.ValueReasonUnsupportedItemType}))
			continue
		}
		if src == "" || dst == "" {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, "source_name and target_name are required", map[string]any{circulation.KeyReason: "missing_name"}))
			continue
		}
		// Duplicate is a pure copy primitive now: no patch here.
		if it.Patch != nil || it.PatchJSON != "" {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, "patch is not supported for duplicate; call edit.patch_meaning after", map[string]any{circulation.KeyReason: "patch_not_supported"}))
			continue
		}

		// Resolve the destination context directory. Defaults to the addressed
		// context (sibling duplicate) when destination_ctx_id is not provided.
		dstCtxDir := l.frame.ContextDir
		crossContext := false
		if destCtxID != "" {
			resolved, derr := resolveDestinationContextDir(l.frame.CtxId, l.frame.ContextDir, destCtxID)
			if derr != nil {
				results = append(results, editErr(base, circulation.ValueCodeNotFound, derr.Error(), map[string]any{circulation.KeyReason: "destination_not_found"}))
				continue
			}
			dstCtxDir = resolved
			crossContext = destCtxID != l.frame.CtxId
		}

		// Reject degenerate duplicate. Only meaningful within the same context:
		// across contexts, identical names refer to distinct elements.
		if !crossContext && strings.EqualFold(src, dst) {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, "source_name and target_name must differ", map[string]any{circulation.KeyReason: "same_name"}))
			continue
		}

		// Context duplicate = duplicate whole child context directory.
		if t == circulation.ValueContext {
			srcDir, err := contextChildDir(l.frame.ContextDir, src)
			if err != nil {
				results = append(results, editErr(base, circulation.ValueCodeNotFound, err.Error(), map[string]any{circulation.KeyReason: "source_not_found"}))
				continue
			}
			if nerr := shared.ValidContextName(dst); nerr != nil {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, nerr.Error(), map[string]any{circulation.KeyReason: "invalid_name"}))
				continue
			}
			dstDir := filepath.Join(dstCtxDir, dst)
			if _, err := os.Stat(dstDir); err == nil {
				results = append(results, editErr(base, circulation.ValueCodeConflict, "target already exists", map[string]any{circulation.KeyReason: "exists"}))
				continue
			}
			if ok, e := ensureWithinDir(dstCtxDir, dstDir); e != nil || !ok {
				results = append(results, editErr(base, circulation.ValueCodeRefused, "scope violation", map[string]any{circulation.KeyReason: "scope_violation"}))
				continue
			}

			allow := func(rel string) bool {
				s := filepath.ToSlash(rel)

				// ignore ".git" at root or anywhere in path
				if s == ".git" || strings.HasPrefix(s, ".git/") || strings.Contains(s, "/.git/") || strings.HasSuffix(s, "/.git") {
					return false
				}
				return true
			}

			// copy directory recursively (excluding .git)
			if err := copyDirTree(srcDir, dstDir, allow); err != nil {
				results = append(results, editErr(base, circulation.ValueCodeInternal, err.Error(), map[string]any{circulation.KeyReason: "copy_failed"}))
				continue
			}
			if err := l.updateParentChildListLocked(dstCtxDir, dst, true); err != nil {
				results = append(results, editErr(base, circulation.ValueCodeInternal, err.Error(), map[string]any{circulation.KeyReason: "parent_update_failed"}))
				continue
			}

			results = append(results, editOK(base))
			continue
		}

		// Non-context: duplicate meaning json, then handle doc local file copy.
		srcMeaningAbs, _, err := meaningPathFor(l.frame.ContextDir, t, src)
		if err != nil {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, err.Error(), map[string]any{circulation.KeyReason: "resolve_failed"}))
			continue
		}
		dstMeaningAbs, _, err := meaningPathFor(dstCtxDir, t, dst)
		if err != nil {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, err.Error(), map[string]any{circulation.KeyReason: "resolve_failed"}))
			continue
		}
		if _, err := os.Stat(dstMeaningAbs); err == nil {
			results = append(results, editErr(base, circulation.ValueCodeConflict, "target already exists", map[string]any{circulation.KeyReason: "exists"}))
			continue
		}

		b, rerr := os.ReadFile(srcMeaningAbs)
		if rerr != nil {
			code := circulation.ValueCodeNotFound
			if !os.IsNotExist(rerr) {
				code = circulation.ValueCodeReadFail
			}
			results = append(results, editErr(base, code, rerr.Error(), map[string]any{circulation.KeyReason: "source_read_failed"}))
			continue
		}
		meaningOrdered, err := parseOrderedJSON(b)
		if err != nil || meaningOrdered == nil || meaningOrdered.kind != 'o' {
			results = append(results, editErr(base, circulation.ValueCodeInvalid, "invalid json", map[string]any{circulation.KeyReason: "invalid_json"}))
			continue
		}
		meaning, _ := meaningOrdered.toAny().(map[string]any)

		// Document special: copy local file if local; set brique.file deterministically to document/<dst>.
		if t == circulation.ValueDocument {
			srcRel, srcAbs, srcIsLocal, derr := docLocalPathFromMeaning(l.frame.ContextDir, src, meaning)
			if derr != nil {
				results = append(results, editErr(base, circulation.ValueCodeInvalid, derr.Error(), map[string]any{circulation.KeyReason: "invalid_doc_path"}))
				continue
			}
			if srcIsLocal {
				// brique.file contains the name with extension; preserve extension from source.
				ext := filepath.Ext(srcRel)
				// Contract: extension MUST be present in brique.file (no deduction here).
				if ext == "" {
					results = append(results, editErr(base,
						circulation.ValueCodeInvalid,
						"document brique.file must include an extension for local documents",
						map[string]any{circulation.KeyReason: "missing_extension", "brique_file": srcRel},
					))
					continue
				}

				// Always use document/<dst><ext> for the duplicated local file.
				dstRel := filepath.ToSlash(filepath.Join(circulation.ValueDocument, dst+ext))
				dstAbs := filepath.Join(dstCtxDir, filepath.FromSlash(dstRel))
				if ok, e := ensureWithinDir(dstCtxDir, dstAbs); e != nil || !ok {
					results = append(results, editErr(base, circulation.ValueCodeRefused, "scope violation", map[string]any{circulation.KeyReason: "scope_violation"}))
					continue
				}
				if _, err := os.Stat(dstAbs); err == nil {
					results = append(results, editErr(base, circulation.ValueCodeConflict, "target document file exists", map[string]any{circulation.KeyReason: "doc_exists"}))
					continue
				}
				// Ensure meaning references dstRel
				syn, _ := meaning[circulation.KeyBrique].(map[string]any)
				if syn == nil {
					syn = map[string]any{}
					meaning[circulation.KeyBrique] = syn
				}
				syn[circulation.KeyFile] = dstRel
				meaningOrdered.objectValue(circulation.KeyBrique).set(circulation.KeyFile, orderedJSONFromAny(dstRel))

				// Copy file
				if err := copyFileAtomic(srcAbs, dstAbs); err != nil {
					results = append(results, editErr(base, circulation.ValueCodeInternal, err.Error(), map[string]any{circulation.KeyReason: "doc_copy_failed"}))
					continue
				}
			}
		}

		// Write target meaning JSON
		if err := atomicWriteOrderedJSON(dstMeaningAbs, meaningOrdered); err != nil {
			results = append(results, editErr(base, circulation.ValueCodeInternal, err.Error(), map[string]any{circulation.KeyReason: "write_failed"}))
			continue
		}

		results = append(results, editOK(base))
	}

	l.notifyIfEdited(results, false)
	l.emitResponseOK(in, map[string]any{
		circulation.KeyResult: results,
	})
}

// copyDirTree
//
// Functional role (Brique DSL):
// - >sequence:
//   - normalize source and destination directories
//   - ensure the destination root exists
//   - walk the source directory tree
//   - filter each relative path through `allow`
//   - create destination directories
//   - copy regular files atomically into the destination tree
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
// - creates directories and files under `dstDir`.
//
// Inputs:
// - srcDir, dstDir string, allow func(rel string) bool.
//
// Outputs:
// - returns error.
//
// Contract:
// - Returns exactly one `error`.
// - Emits no response, trace, or outbound message.
// - Reports failure via returned `error`; callers convert it to circulation response semantics.
// - A copy failure may leave partially created directories or files under `dstDir`.

func copyDirTree(srcDir, dstDir string, allow func(rel string) bool) error {
	srcDir = filepath.Clean(srcDir)
	dstDir = filepath.Clean(dstDir)
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	return filepath.WalkDir(srcDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		if allow != nil && !allow(rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		dstPath := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(dstPath, 0o755)
		}
		// file copy (stream) + atomic replace
		return copyFileAtomic(p, dstPath)
	})
}
