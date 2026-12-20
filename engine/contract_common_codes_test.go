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

package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// closedErrorCodes is the closed list of EC-2 (engine/README.md).
var closedErrorCodes = []string{"refused", "invalid", "not_found", "unauthorized", "conflict", "timeout",
	"unavailable", "internal", "configuration", "read_fail"}

var closedOutcomes = map[string]bool{"not_run": true, "unknown": true}

// EC-2: the error codes are a closed list. The README lists it, the
// circulation constants are exactly that list, and no engine source sets an
// error code or an outcome to a string outside it: a code is always one of
// the constants, or a literal of the list.
//
//brique:covers EC-2
func TestEngineErrorCodesAreClosed(t *testing.T) {
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	ec2 := string(readme)
	if i := strings.Index(ec2, "**EC-2"); i >= 0 {
		ec2 = ec2[i:]
		if j := strings.Index(ec2[1:], "**EC-3"); j >= 0 {
			ec2 = ec2[:j+1]
		}
	} else {
		t.Fatal("README has no EC-2")
	}
	closed := map[string]bool{}
	for _, code := range closedErrorCodes {
		closed[code] = true
		if !strings.Contains(ec2, "`"+code+"`") {
			t.Errorf("EC-2 in README does not list %q", code)
		}
	}

	fset := token.NewFileSet()
	values, err := parser.ParseFile(fset, filepath.Join("circulation", "values.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	constants := []string{}
	ast.Inspect(values, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		for i, name := range spec.Names {
			if strings.HasPrefix(name.Name, "ValueCode") && i < len(spec.Values) {
				if lit, ok := spec.Values[i].(*ast.BasicLit); ok {
					value, _ := strconv.Unquote(lit.Value)
					constants = append(constants, value)
				}
			}
		}
		return true
	})
	sort.Strings(constants)
	want := append([]string(nil), closedErrorCodes...)
	sort.Strings(want)
	if strings.Join(constants, ",") != strings.Join(want, ",") {
		t.Errorf("circulation ValueCode constants %v differ from the EC-2 list %v", constants, want)
	}

	// The response error is a circulation.ResponseProblem. Its code is either a
	// constant, a literal, or a parameter of the function that builds it: the
	// callers of that function are then checked the same way, transitively.
	type param struct {
		fn    string
		index int
	}
	files := map[string]*ast.File{}
	err = filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == "sandbox" || entry.Name() == "testdata") {
			return filepath.SkipDir
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		files[path] = file
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	literal := func(expr ast.Expr) (string, bool) {
		lit, ok := expr.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return "", false
		}
		value, err := strconv.Unquote(lit.Value)
		return value, err == nil
	}
	isName := func(expr ast.Expr, name string) bool {
		switch e := expr.(type) {
		case *ast.Ident:
			return e.Name == name
		case *ast.SelectorExpr:
			return e.Sel.Name == name
		}
		return false
	}
	paramIndex := func(fn *ast.FuncDecl, name string) int {
		index := 0
		for _, field := range fn.Type.Params.List {
			if len(field.Names) == 0 {
				index++
				continue
			}
			for _, n := range field.Names {
				if n.Name == name {
					return index
				}
				index++
			}
		}
		return -1
	}
	decls := []*ast.FuncDecl{}
	for _, file := range files {
		for _, decl := range file.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Body != nil {
				decls = append(decls, fn)
			}
		}
	}
	marked := map[param]bool{}
	queue := []param{}
	// check reports a literal outside the list, or follows a parameter.
	check := func(fn *ast.FuncDecl, expr ast.Expr, where string) {
		if value, ok := literal(expr); ok {
			if !closed[value] {
				t.Errorf("%s: error code %q is not in the EC-2 list", where, value)
			}
			return
		}
		if sel, ok := expr.(*ast.SelectorExpr); ok {
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "circulation" && !strings.HasPrefix(sel.Sel.Name, "ValueCode") {
				t.Errorf("%s: error code circulation.%s is not a ValueCode constant", where, sel.Sel.Name)
			}
			return
		}
		if id, ok := expr.(*ast.Ident); ok {
			if i := paramIndex(fn, id.Name); i >= 0 {
				p := param{fn.Name.Name, i}
				if !marked[p] {
					marked[p] = true
					queue = append(queue, p)
				}
			}
		}
	}
	problems := 0
	for _, fn := range decls {
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.CompositeLit:
				if node.Type == nil || !isName(node.Type, "ResponseProblem") {
					return true
				}
				problems++
				for _, elt := range node.Elts {
					if kv, ok := elt.(*ast.KeyValueExpr); ok && isName(kv.Key, "Code") {
						check(fn, kv.Value, fset.Position(kv.Pos()).String())
					}
				}
			case *ast.KeyValueExpr:
				if value, ok := literal(node.Value); ok && isName(node.Key, "KeyOutcome") && !closedOutcomes[value] {
					t.Errorf("%s: outcome %q is neither not_run nor unknown", fset.Position(node.Pos()), value)
				}
			}
			return true
		})
	}
	if problems == 0 {
		t.Fatal("no ResponseProblem literal was found: the scan is broken")
	}
	for len(queue) > 0 {
		target := queue[0]
		queue = queue[1:]
		for _, fn := range decls {
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || !isName(call.Fun, target.fn) || target.index >= len(call.Args) {
					return true
				}
				check(fn, call.Args[target.index], fset.Position(call.Pos()).String()+" "+target.fn)
				return true
			})
		}
	}
	if len(marked) < 3 {
		t.Fatal("no function taking an error code was found: the scan is broken")
	}
}
