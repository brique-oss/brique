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

// reflexive/reflexive_read.go
//
// Navigation / Read capabilities (Reflexive).
//
// - This file only wires the capability surface + handler stubs.
// - No semantic interpretation.
// - No mutation.
// - Real implementations can be added later without changing the loop.
//
// Contract reminders:
// - Handlers are called from ReflexiveLoop job goroutine (inbox never blocks).
// - Responses are emitted via Comm through ReflexiveLoop helpers.

import (
	"encoding/json"
	"os"
	"path"
	"path/filepath"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/shared"
)

// capReadDocument
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/read.document.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
func (l *ReflexiveLoop) capReadDocument(msg circulation.Message) {
	if msg.Kind != circulation.ValueKindIntention {
		return
	}
	in := msg.Intention

	// -----------------------------
	// 1) The caller: another instance never receives a path of this machine and
	//    always receives the content (read.document.json). The door has already
	//    decided each document on its own (reflexiveItemSpecs).
	// -----------------------------
	external := strings.HasPrefix(strings.TrimSpace(string(in.From.Context)), "@ext_")
	wantData := external
	if in.Params != nil {
		if asked, _ := in.Params[circulation.KeyData].(bool); asked {
			wantData = true
		}
	}

	// -----------------------------
	// 2) Parse params
	// -----------------------------
	type reqItem struct {
		Name     string `json:"name"`
		Range    any
		HasRange bool
	}
	var items []reqItem

	if in.Params != nil {
		raw, ok := in.Params[circulation.KeyItems].([]any)
		if ok {
			items = make([]reqItem, 0, len(raw))
			for _, it := range raw {
				m, ok := it.(map[string]any)
				if !ok || m == nil {
					continue
				}
				name, _ := m[circulation.KeyName].(string)
				rangeRaw, hasRange := m[circulation.KeyDataRange]
				items = append(items, reqItem{Name: shared.FoldElementName(name), Range: rangeRaw, HasRange: hasRange})
			}
		}
	}

	if len(items) == 0 {
		l.emitResponseError(errorResp(
			in,
			circulation.ValueCodeInvalid,
			map[string]any{
				circulation.KeyReason:  circulation.ValueReasonInvalidParams,
				circulation.KeyMissing: circulation.KeyItems,
			},
			"params.items is required",
		))
		return
	}

	// -----------------------------
	// 3) Resolve each document
	// -----------------------------
	type outErr struct {
		Code    string         `json:"code"`
		Message string         `json:"message"`
		Details map[string]any `json:"details,omitempty"`
	}
	type outTarget struct {
		Kind string `json:"kind"`          // "local" | "ref"
		Rel  string `json:"rel,omitempty"` // relative to context root (for local)
		Abs  string `json:"abs,omitempty"` // absolute fs path (for local)
		Ref  string `json:"ref,omitempty"` // external ref/uri (for ref)
	}
	type outItem struct {
		Ok     bool       `json:"ok"`
		Name   string     `json:"name"`
		Target *outTarget `json:"target,omitempty"` // absent on failure: a missing and a refused document answer alike
		Error  *outErr    `json:"error,omitempty"`
		Data   any        `json:"data,omitempty"`
	}

	readJSONFile := func(abs string) (map[string]any, error) {
		b, err := os.ReadFile(abs)
		if err != nil {
			return nil, err
		}
		var doc map[string]any
		if err := json.Unmarshal(b, &doc); err != nil {
			return nil, err
		}
		return doc, nil
	}

	getBrique := func(doc map[string]any) map[string]any {
		if doc == nil {
			return nil
		}
		m, _ := doc[circulation.KeyBrique].(map[string]any)
		return m
	}

	// extractDocTarget resolves doc by name:
	// - reads <ctxDir>/document/<name>.json
	// - if brique.ref|href|uri => Kind="ref"
	// - else if brique.file|content|content_path => local pointer
	// - else fallback to local convention: document/<name>
	extractDocTarget := func(reqName string) (outTarget, bool, string) {
		reqName = strings.TrimSpace(reqName)
		if reqName == "" {
			return outTarget{}, false, "missing_name"
		}
		reqName = shared.FoldElementName(reqName)
		if validElementName(reqName) != nil {
			return outTarget{}, false, "invalid_name"
		}

		// Descriptor location: <ctxDir>/document/<name>.json
		descAbs := filepath.Join(l.frame.ContextDir, circulation.ValueDocument, reqName+DocumentDescriptorExt)

		doc, err := readJSONFile(descAbs)
		if err != nil {
			if os.IsNotExist(err) {
				// Strict design: a Document is an element anchored by its descriptor.
				// No fallback to raw files under document/ when descriptor is missing.
				return outTarget{}, false, "descriptor_not_found"
			}
			return outTarget{}, false, "descriptor_read_error"
		}

		syn := getBrique(doc)

		// 1) External reference
		if syn != nil {
			if v, ok := syn[circulation.KeyRef].(string); ok && strings.TrimSpace(v) != "" {
				return outTarget{Kind: circulation.ValueRef, Ref: strings.TrimSpace(v)}, true, ""
			}
		}

		// 2) Local content pointer (or deterministic default)
		contentRel := ""
		if syn != nil {
			// prefer canonical key if you have one
			if v, ok := syn[circulation.KeyFile].(string); ok && strings.TrimSpace(v) != "" {
				contentRel = strings.TrimSpace(v)
			}
		}
		if contentRel == "" {
			return outTarget{}, false, "missing_content_pointer"
		}

		// Normalize to slash, clean, enforce non-absolute and non-parent escape.
		contentRel = strings.ReplaceAll(contentRel, "\\", "/")
		contentRel = path.Clean(contentRel)
		if contentRel == "." || contentRel == "" {
			return outTarget{}, false, "invalid_content_path"
		}
		if strings.HasPrefix(contentRel, "/") || contentRel == ".." || strings.HasPrefix(contentRel, "../") {
			return outTarget{}, false, "invalid_content_path"
		}

		// Enforce under document/ ; if caller gave "file.md", assume document/file.md
		if contentRel != circulation.ValueDocument && !strings.HasPrefix(contentRel, circulation.ValueDocument+"/") {
			contentRel = filepath.ToSlash(filepath.Join(circulation.ValueDocument, contentRel))
		}

		contentAbs := filepath.Join(l.frame.ContextDir, filepath.FromSlash(contentRel))
		if _, err := os.Stat(contentAbs); err != nil {
			if os.IsNotExist(err) {
				return outTarget{}, false, "content_not_found"
			}
			return outTarget{}, false, "content_stat_error"
		}

		return outTarget{Kind: circulation.ValueLocal, Rel: contentRel, Abs: contentAbs}, true, ""
	}

	results := make([]outItem, 0, len(items))
	for _, it := range items {
		reqName := it.Name

		tgt, ok, reason := extractDocTarget(reqName)
		if !ok {
			code := circulation.ValueCodeNotFound
			msg := "document not found"

			switch reason {
			case "missing_name":
				code = circulation.ValueCodeInvalid
				msg = "missing document name"
			case "missing_content_pointer":
				code = circulation.ValueCodeInvalid
				msg = "document descriptor missing brique.file or brique.ref"
			case "descriptor_not_found":
				code = circulation.ValueCodeNotFound
				msg = "document descriptor not found"
			case "descriptor_read_error", "content_stat_error":
				code = circulation.ValueCodeInternal
				msg = "document resolution failed"
			case "invalid_content_path":
				code = circulation.ValueCodeInvalid
				msg = "invalid document content path"
			case "content_not_found":
				code = circulation.ValueCodeNotFound
				msg = "document content not found"
			}

			results = append(results, outItem{
				Ok:   false,
				Name: reqName,
				Error: &outErr{
					Code:    code,
					Message: msg,
					Details: map[string]any{circulation.KeyReason: reason},
				},
			})
			continue
		}

		item := outItem{Ok: true, Name: reqName, Target: &tgt}
		if wantData && tgt.Kind == circulation.ValueLocal {
			want, rangeErr := parseDocumentRange(it.Range, it.HasRange)
			var data map[string]any
			if rangeErr == nil {
				data, rangeErr = documentData(tgt.Abs, want)
			}
			if rangeErr != nil {
				results = append(results, outItem{Ok: false, Name: reqName, Error: &outErr{
					Code: circulation.ValueCodeInvalid, Message: rangeErr.Error(),
					Details: map[string]any{circulation.KeyReason: "invalid_request"},
				}})
				continue
			}
			item.Data = data
		}
		if external {
			item.Target.Abs = "" // a path of this machine means nothing to another instance
		}
		results = append(results, item)
	}

	l.emitResponseOK(in, map[string]any{
		circulation.KeyTotal:  len(results),
		circulation.KeyResult: results,
	})
}
