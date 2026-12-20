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
	"os"
	"path/filepath"
	"sort"
	"strings"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/security/admission"
)

// anyToInt
//
// Functional role (Brique DSL):
// - >sequence:
//   - inspect the dynamic type of the input value
//   - convert supported numeric-like values to `int`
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
// - returns (int, bool).
//
// Contract:
// - Returns exactly one `(int, bool)` pair.
// - Emits no response, trace, or outbound message.
// - Returns `0`, `false` when conversion is not supported.

func anyToInt(v any) (int, bool) {
	switch x := v.(type) {
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	case float32:
		return int(x), true
	case json.Number:
		i, err := x.Int64()
		return int(i), err == nil
	case uint:
		return int(x), true
	case uint64:
		return int(x), true
	default:
		return 0, false
	}
}

// capReadStructure
//
// External interaction contract source of truth:
// - engine/reflexive/capacity/read.structure.json
//
// Keep this header minimal.
// Update the capacity descriptor when external behavior changes.
// NavItem is one node of the read.structure navigation tree.
type NavItem struct {
	Path          string    `json:"path"`
	Kind          string    `json:"kind"`
	Name          string    `json:"name,omitempty"`
	ChildrenTotal int       `json:"children_total"`
	ChildrenTrunc bool      `json:"children_truncated,omitempty"`
	Children      []NavItem `json:"children,omitempty"`
}

// descriptorFileNode lists the "<ext>" descriptor files of dir/<sub> (sorted,
// bounded by maxPerPath). ok is false when the sub-directory does not exist.
func descriptorFileNode(dir, relPath, sub, ext string, maxPerPath int, pathJoin func(...string) string, keep func(name string) bool) (NavItem, bool) {
	subDir := filepath.Join(dir, sub)
	if st, err := os.Stat(subDir); err != nil || !st.IsDir() {
		return NavItem{}, false
	}
	ents, _ := os.ReadDir(subDir)
	var names []string
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || n == "" || strings.HasPrefix(n, ".") {
			continue
		}
		if strings.HasSuffix(strings.ToLower(n), ext) && (keep == nil || keep(n[:len(n)-len(ext)])) {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	if keep != nil && len(names) == 0 {
		return NavItem{}, false // an external caller is not told the directory exists
	}
	total := len(names)
	shown := names
	if total > maxPerPath {
		shown = names[:maxPerPath]
	}
	node := NavItem{
		Path:          pathJoin(relPath, sub),
		Kind:          circulation.ValueDir,
		Name:          sub,
		ChildrenTotal: total,
		ChildrenTrunc: total > len(shown),
	}
	for _, fn := range shown {
		node.Children = append(node.Children, NavItem{Path: pathJoin(relPath, sub, fn), Kind: sub, Name: fn})
	}
	return node, true
}

// idDirNode builds the NavItem of dir/<sub> from an id lister (matter,
// structure). ok is false when the sub-directory does not exist.
func idDirNode(dir, relPath, sub, itemKind string, pathJoin func(...string) string, list func(dir string) ([]string, int), hideEmpty bool) (NavItem, bool) {
	if st, err := os.Stat(filepath.Join(dir, sub)); err != nil || !st.IsDir() {
		return NavItem{}, false
	}
	ids, total := list(dir)
	if total == 0 && len(ids) == 0 && hideEmpty {
		return NavItem{}, false
	}
	node := NavItem{
		Path:          pathJoin(relPath, sub),
		Kind:          circulation.ValueDir,
		Name:          sub,
		ChildrenTotal: total,
		ChildrenTrunc: total > len(ids),
	}
	for _, id := range ids {
		node.Children = append(node.Children, NavItem{Path: pathJoin(relPath, sub, id), Kind: itemKind, Name: id})
	}
	return node, true
}

// Upper bounds for read.structure: the request cannot make one call walk the
// whole instance or return an unbounded listing.
// The defaults are those the descriptor capacity/read.structure.json states (a test compares them).
const (
	defaultReadStructureDepth   = 1
	maxReadStructureDepth       = 16
	defaultReadStructurePerPath = 50
	maxReadStructurePerPath     = 1000
	// A whole answer is bounded too: a caller that reads a context with its content gets a listing it can read, not the file tree of
	// a whole code directory. The default suits a model; a caller that needs more asks for it, up to the hard limit.
	defaultReadStructureNodes = 150
	maxReadStructureNodes     = 5000
)

// limitNavNodes keeps the first max nodes of the tree in breadth-first order (the levels nearest the root come whole before any deeper
// one) and drops the rest; a node that lost children says so (children_truncated, its children_total stays the real number). It returns
// the number of nodes the tree had.
func limitNavNodes(root *NavItem, max int) int {
	total := 0
	queue := []*NavItem{root}
	for len(queue) > 0 {
		node := queue[0]
		queue = queue[1:]
		total++
		kept := node.Children[:0:0]
		for index := range node.Children {
			if total+len(queue)+len(kept) >= max {
				node.ChildrenTrunc = true
				break
			}
			kept = append(kept, node.Children[index])
		}
		node.Children = kept
		for index := range node.Children {
			queue = append(queue, &node.Children[index])
		}
	}
	return total
}

// compactNav is the lean form of a structure tree (format "compact"), made for a reader that pays for every byte, a model: no path on a node
// (it is the names from the root down), a leaf is just its name, and the kind a directory's leaves share is said once (leaf_kind). Nothing the
// full form says is lost: a node that is not a plain leaf keeps its kind, its real number of children (total) and its truncation.
type compactNav struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Total     int    `json:"total,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	LeafKind  string `json:"leaf_kind,omitempty"`
	Children  []any  `json:"children,omitempty"`
}

func navName(node NavItem) string {
	if node.Name != "" {
		return node.Name
	}
	return filepath.Base(filepath.FromSlash(node.Path))
}

func isNavLeaf(node NavItem, leafKind string) bool {
	return len(node.Children) == 0 && node.ChildrenTotal == 0 && !node.ChildrenTrunc && node.Kind == leafKind &&
		(node.Name == "" || node.Name == filepath.Base(filepath.FromSlash(node.Path)))
}

func compactOf(node NavItem) compactNav {
	out := compactNav{Name: navName(node), Kind: node.Kind, Total: node.ChildrenTotal, Truncated: node.ChildrenTrunc}
	if len(node.Children) == 0 {
		return out
	}
	// the leaf kind is the commonest kind among the children that have no children of their own
	counts := map[string]int{}
	order := []string{}
	for _, child := range node.Children {
		if len(child.Children) == 0 && child.ChildrenTotal == 0 && !child.ChildrenTrunc {
			if counts[child.Kind] == 0 {
				order = append(order, child.Kind)
			}
			counts[child.Kind]++
		}
	}
	best := 0
	for _, kind := range order {
		if counts[kind] > best {
			best, out.LeafKind = counts[kind], kind
		}
	}
	for _, child := range node.Children {
		if isNavLeaf(child, out.LeafKind) {
			out.Children = append(out.Children, navName(child))
		} else {
			out.Children = append(out.Children, compactOf(child))
		}
	}
	return out
}

func countNavNodes(node NavItem) int {
	total := 1
	for _, child := range node.Children {
		total += countNavNodes(child)
	}
	return total
}

func (l *ReflexiveLoop) capReadStructure(msg circulation.Message) {
	in := msg.Intention
	r, ok := l.newStructureRead(in)
	if !ok {
		return
	}
	targetDir, rel, ok := r.resolveScope()
	if !ok {
		return
	}
	root, rootShown := r.contextNode(targetDir, rel, r.depth)
	if r.external && r.scope != "" && !rootShown && len(root.Children) == 0 {
		// Nothing of that child context is readable, not even below it: it does not
		// exist as far as this caller can tell.
		r.fail(circulation.ValueCodeNotFound, "scope_not_found", "scope not found")
		return
	}
	nodesTotal := countNavNodes(root)
	if nodesTotal > r.maxNodes {
		limitNavNodes(&root, r.maxNodes)
	}
	var shownRoot any = root
	format := "full"
	if r.compact {
		shownRoot, format = compactOf(root), "compact"
	}
	l.emitResponseOK(in, map[string]any{
		circulation.KeyRoot: shownRoot,
		circulation.KeyParams: map[string]any{
			circulation.KeyScope:      r.scope,
			circulation.KeyDepth:      r.depth,
			circulation.KeyMaxPerPath: r.maxPerPath,
			"max_nodes":               r.maxNodes,
			"format":                  format,
		},
		"nodes_total":    nodesTotal,
		"nodes_returned": countNavNodes(root),
		"truncated":      nodesTotal > r.maxNodes,
	})
}

// structureRead is one read.structure call: its bounds, and what an external
// caller may read (model §9.1, D20).
type structureRead struct {
	l          *ReflexiveLoop
	in         circulation.Intention
	scope      string
	depth      int
	maxPerPath int
	maxNodes   int
	compact    bool
	readScope  *admission.ReadScope
	external   bool
	// visited guards the hierarchy-only walk against a child list that loops
	// back through a symbolic link.
	visited map[string]struct{}
}

// newStructureRead reads and bounds the parameters: depth 0 to the maximum,
// max_per_path and max_nodes back to their defaults when not positive and
// bounded by their maximum, format full or compact.
func (l *ReflexiveLoop) newStructureRead(in circulation.Intention) (*structureRead, bool) {
	r := &structureRead{l: l, in: in, depth: defaultReadStructureDepth, maxPerPath: defaultReadStructurePerPath,
		maxNodes: defaultReadStructureNodes, visited: make(map[string]struct{})}
	if in.Params != nil {
		if s, ok := in.Params[circulation.KeyScope].(string); ok {
			r.scope = strings.Trim(strings.TrimSpace(s), "/")
		}
		if v, ok := anyToInt(in.Params[configuration.KeyDepth]); ok {
			r.depth = v
		}
		if v, ok := anyToInt(in.Params[configuration.KeyMaxPerPath]); ok {
			r.maxPerPath = v
		}
		if v, ok := anyToInt(in.Params["max_nodes"]); ok {
			r.maxNodes = v
		}
		if f, ok := in.Params["format"].(string); ok {
			switch f {
			case "", "full":
			case "compact":
				r.compact = true
			default:
				l.emitResponseError(errorResp(in, circulation.ValueCodeInvalid,
					map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidParams, "field": "format"},
					"format must be full or compact"))
				return nil, false
			}
		}
	}
	r.depth = min(max(r.depth, 0), maxReadStructureDepth)
	if r.maxPerPath <= 0 {
		r.maxPerPath = defaultReadStructurePerPath
	}
	r.maxPerPath = min(r.maxPerPath, maxReadStructurePerPath)
	if r.maxNodes <= 0 {
		r.maxNodes = defaultReadStructureNodes
	}
	r.maxNodes = min(r.maxNodes, maxReadStructureNodes)
	r.readScope = l.externalReadScope(in)
	r.external = r.readScope != nil
	return r, true
}

func (r *structureRead) fail(code, reason, message string) {
	r.l.emitResponseError(errorResp(r.in, code, map[string]any{circulation.KeyReason: reason}, message))
}

func (r *structureRead) canSee(dir, kind, name string) bool {
	return !r.external || r.readScope.CanRead(r.l.absoluteContext(dir), kind, name)
}

func (r *structureRead) keepIn(dir, kind string) func(string) bool {
	if !r.external {
		return nil
	}
	return func(name string) bool { return r.canSee(dir, kind, name) }
}

// resolveScope resolves params.scope, a single child context name, to its
// directory. A child the external caller can neither read nor reach anything
// readable through is, to it, a context that does not exist.
func (r *structureRead) resolveScope() (string, string, bool) {
	l := r.l
	if r.scope == "" {
		return l.frame.ContextDir, "", true
	}
	if strings.Contains(r.scope, "/") || strings.Contains(r.scope, "\\") {
		r.fail(circulation.ValueCodeInvalid, "invalid_scope", "scope must be a single child context name (no path)")
		return "", "", false
	}
	s := strings.TrimSpace(r.scope)
	if s == "" || s == "." || s == ".." {
		r.fail(circulation.ValueCodeInvalid, "invalid_scope", "invalid scope name")
		return "", "", false
	}
	next := filepath.Join(l.frame.ContextDir, s)
	if st, err := os.Stat(next); err != nil || !st.IsDir() {
		r.fail(circulation.ValueCodeNotFound, "scope_not_found", "scope not found")
		return "", "", false
	}
	if _, err := os.Stat(filepath.Join(next, ContextDescriptorFilename)); err != nil {
		r.fail(circulation.ValueCodeNotFound, "scope_not_a_context", "scope is not a context")
		return "", "", false
	}
	if r.external && !r.readScope.CanRead(l.absoluteContext(next), circulation.ValueContext, "") && !r.readScope.MayContainReadable(l.absoluteContext(next)) {
		r.fail(circulation.ValueCodeNotFound, "scope_not_found", "scope not found")
		return "", "", false
	}
	return next, navPathJoin(s), true
}

// navPathJoin joins path parts, trimmed of spaces and slashes, skipping empty ones.
func navPathJoin(parts ...string) string {
	var cleaned []string
	for _, p := range parts {
		p = strings.Trim(strings.TrimSpace(p), "/")
		if p != "" {
			cleaned = append(cleaned, p)
		}
	}
	return strings.Join(cleaned, "/")
}

// readContextChildren reads the context name and the sorted child list of the
// context.json of dir; an unreadable descriptor gives neither.
func readContextChildren(dir string) (ctxName string, children []string) {
	b, err := os.ReadFile(filepath.Join(dir, ContextDescriptorFilename))
	if err != nil {
		return "", nil
	}
	var root map[string]any
	if err := json.Unmarshal(b, &root); err != nil {
		return "", nil
	}
	syn, _ := root[circulation.KeyBrique].(map[string]any)
	if syn == nil {
		return "", nil
	}
	if v, ok := syn[configuration.KeyContextName].(string); ok {
		ctxName = v
	}
	if arr, ok := syn[configuration.KeyChildList].([]any); ok {
		for _, it := range arr {
			if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
				children = append(children, strings.TrimSpace(s))
			}
		}
	}
	sort.Strings(children)
	return ctxName, children
}

// listIDs lists the readable ids of the <genre>/<id><ext> files of dir (the
// disk is the source of truth, flat layout), sorted, at most maxPerPath, with
// their total.
func (r *structureRead) listIDs(dir, genre, ext string) (ids []string, total int) {
	ents, err := os.ReadDir(filepath.Join(dir, genre))
	if err != nil {
		return nil, 0 // a missing directory is empty
	}
	for _, e := range ents {
		if e.IsDir() {
			continue
		}
		name := strings.TrimSpace(e.Name())
		if name == "" || strings.HasPrefix(name, ".") || !strings.HasSuffix(strings.ToLower(name), ext) {
			continue
		}
		id := strings.TrimSuffix(name, ext)
		if id == "" || !r.canSee(dir, genre, id) {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	total = len(ids)
	if total > r.maxPerPath {
		ids = ids[:r.maxPerPath]
	}
	return ids, total
}

// contextNode builds the node of one context, pre-order (node then children).
//
// shown is false only for an external caller that may not read this context:
// node.Children then holds the readable descendants, which the caller splices
// into the nearest readable ancestor under their own relative path (Z04). The
// unreadable context's name and elements are never part of the result.
func (r *structureRead) contextNode(dir, relPath string, depthCtx int) (NavItem, bool) {
	ctxName, childCtx := readContextChildren(dir)
	readable := r.canSee(dir, circulation.ValueContext, "")
	if !readable {
		ctxName = ""
	}
	node := NavItem{Path: relPath, Kind: circulation.ValueContext, Name: ctxName}
	if r.depth == 0 {
		return r.hierarchyNode(node, dir, childCtx), readable
	}
	children := make([]NavItem, 0, 8)
	if readable {
		children = append(children, r.elementNodes(dir, relPath)...)
	}
	// Child contexts (recursive by depthCtx).
	if depthCtx > 0 && len(childCtx) > 0 {
		shown := childCtx
		if len(childCtx) > r.maxPerPath && !r.external {
			shown = childCtx[:r.maxPerPath]
		}
		for _, ch := range shown {
			chDir := filepath.Join(dir, ch)
			if st, err := os.Stat(chDir); err != nil || !st.IsDir() {
				continue
			}
			children = r.attach(children, chDir, navPathJoin(relPath, ch), depthCtx-1)
		}
	}
	r.finish(&node, children)
	return node, readable
}

// attach builds one child context and adds it, or its readable descendants when
// it is not itself readable. Subtrees that cannot hold anything readable are not
// even walked.
func (r *structureRead) attach(children []NavItem, chDir, chRel string, remaining int) []NavItem {
	if r.external && !r.readScope.MayContainReadable(r.l.absoluteContext(chDir)) {
		return children
	}
	child, shown := r.contextNode(chDir, chRel, remaining)
	if shown {
		return append(children, child)
	}
	return append(children, child.Children...)
}

// finish sorts the siblings (deterministic) and applies max_per_path to the node.
func (r *structureRead) finish(node *NavItem, children []NavItem) {
	sort.Slice(children, func(i, j int) bool { return children[i].Path < children[j].Path })
	node.ChildrenTotal = len(children)
	if node.ChildrenTotal > r.maxPerPath {
		node.ChildrenTrunc = true
		node.Children = children[:r.maxPerPath]
	} else {
		node.Children = children
	}
}

// hierarchyNode is the node of depth 0: the child contexts only, the whole tree
// down, each context once.
func (r *structureRead) hierarchyNode(node NavItem, dir string, childCtx []string) NavItem {
	canonicalDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		canonicalDir = filepath.Clean(dir)
	}
	if _, seen := r.visited[canonicalDir]; seen {
		return node
	}
	r.visited[canonicalDir] = struct{}{}
	var validChildren []string
	for _, ch := range childCtx {
		if st, err := os.Stat(filepath.Join(dir, ch)); err == nil && st.IsDir() {
			validChildren = append(validChildren, ch)
		}
	}
	if r.external {
		// Filter first, truncate after: the page is made of readable contexts
		// only, so an unreadable prefix cannot hide the rest.
		var children []NavItem
		for _, ch := range validChildren {
			children = r.attach(children, filepath.Join(dir, ch), navPathJoin(node.Path, ch), 0)
		}
		r.finish(&node, children)
		return node
	}
	shown := validChildren
	if len(validChildren) > r.maxPerPath {
		shown = validChildren[:r.maxPerPath]
	}
	children := make([]NavItem, 0, len(shown))
	for _, ch := range shown {
		child, _ := r.contextNode(filepath.Join(dir, ch), navPathJoin(node.Path, ch), 0)
		children = append(children, child)
	}
	node.ChildrenTotal = len(validChildren)
	node.ChildrenTrunc = len(validChildren) > len(children)
	node.Children = children
	return node
}

// elementNodes lists the elements of a readable context: context.json, the
// descriptor directories, matter and structure by id, and, for a local caller,
// the code/ and ui/ trees (not a resource genre of the policy, so an external
// caller never sees them).
func (r *structureRead) elementNodes(dir, relPath string) []NavItem {
	var nodes []NavItem
	if _, err := os.Stat(filepath.Join(dir, ContextDescriptorFilename)); err == nil {
		nodes = append(nodes, NavItem{Path: navPathJoin(relPath, ContextDescriptorFilename),
			Kind: circulation.ValueContextFile, Name: ContextDescriptorFilename})
	}
	for _, kind := range []struct{ dir, ext string }{
		{circulation.ValueCapacity, CapacityDescriptorExt},
		{circulation.ValueDocument, DocumentDescriptorExt},
		{circulation.ValueSchema, SchemaDescriptorExt},
	} {
		if n, ok := descriptorFileNode(dir, relPath, kind.dir, kind.ext, r.maxPerPath, navPathJoin, r.keepIn(dir, kind.dir)); ok {
			nodes = append(nodes, n)
		}
	}
	listMatter := func(d string) ([]string, int) { return r.listIDs(d, circulation.ValueMatter, MatterDescriptorExt) }
	listStructure := func(d string) ([]string, int) {
		return r.listIDs(d, circulation.ValueStructure, StructureDescriptorExt)
	}
	if n, ok := idDirNode(dir, relPath, circulation.ValueMatter, circulation.ValueMatterItem, navPathJoin, listMatter, r.external); ok {
		nodes = append(nodes, n)
	}
	if n, ok := idDirNode(dir, relPath, circulation.ValueStructure, circulation.ValueStructureItem, navPathJoin, listStructure, r.external); ok {
		nodes = append(nodes, n)
	}
	if r.external {
		return nodes
	}
	for _, dirName := range []string{"code", "ui"} {
		absDir := filepath.Join(dir, dirName)
		if st, err := os.Stat(absDir); err == nil && st.IsDir() {
			nodes = append(nodes, scanGenericDir(absDir, navPathJoin(relPath, dirName), r.maxPerPath))
		}
	}
	return nodes
}

// scanGenericDir lists a directory tree, hidden entries excepted, each level
// bounded by maxPerPath.
func scanGenericDir(absDir, relBase string, maxPerPath int) NavItem {
	node := NavItem{Path: relBase, Kind: circulation.ValueDir, Name: filepath.Base(absDir)}
	ents, _ := os.ReadDir(absDir)
	for _, e := range ents {
		eName := e.Name()
		if eName == "" || strings.HasPrefix(eName, ".") {
			continue
		}
		childRel := navPathJoin(relBase, eName)
		if e.IsDir() {
			node.Children = append(node.Children, scanGenericDir(filepath.Join(absDir, eName), childRel, maxPerPath))
		} else {
			node.Children = append(node.Children, NavItem{Path: childRel, Kind: "file", Name: eName})
		}
	}
	node.ChildrenTotal = len(node.Children)
	if node.ChildrenTotal > maxPerPath {
		node.ChildrenTrunc = true
		node.Children = node.Children[:maxPerPath]
	}
	return node
}
