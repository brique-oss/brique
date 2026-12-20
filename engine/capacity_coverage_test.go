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

// The coverage of the engine capacity contracts (engine/README.md, Engine
// capacity contract), on the model of the contract tests of the instance
// template: every clause of every engine capacity descriptor (invariants,
// success, failure) and every common guarantee (EC-n, MG-n) is proven by a test
// that declares it, or is listed in engine/capacity_coverage.json as an accepted
// gap (with its reason) or as a gap still to close. A declaration that matches
// no clause, a gap that is in fact covered, a contract test file that is missing
// or declares nothing: each fails the suite, so the matrix cannot say something
// false.
//
// A test declares what it proves in its doc comment, one line per clause:
//
//	//brique:covers matter.write | Every committed revision is strictly greater
//	//brique:covers EC-4
//
// The text after "|" is a prefix of the clause.

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const coverageMatrixFile = "capacity_coverage.json"

var coverageFamilies = []string{"communication", "execution", "matter", "reflexive", "trace"}

type coverageEntry struct {
	ContractTest string            `json:"contract_test"`
	AcceptedGaps map[string]string `json:"accepted_gaps"`
	Gaps         map[string]string `json:"gaps"`
}

type coverageMatrix struct {
	Description string                   `json:"description"`
	Common      coverageEntry            `json:"common"`
	Capacities  map[string]coverageEntry `json:"capacities"`
}

// coverageClause is one line of a contract.
type coverageClause struct {
	section, text string
}

type coverageDirective struct {
	capacity, prefix, test, file string
}

func loadCoverageMatrix(t *testing.T) coverageMatrix {
	t.Helper()
	raw, err := os.ReadFile(coverageMatrixFile)
	if err != nil {
		t.Fatal(err)
	}
	var matrix coverageMatrix
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&matrix); err != nil {
		t.Fatalf("%s: %v", coverageMatrixFile, err)
	}
	return matrix
}

// engineContractClauses reads every engine capacity descriptor.
func engineContractClauses(t *testing.T) map[string][]coverageClause {
	t.Helper()
	out := map[string][]coverageClause{}
	for _, family := range coverageFamilies {
		paths, err := filepath.Glob(filepath.Join(family, "capacity", "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var descriptor struct {
				Brique struct {
					CapName string `json:"cap_name"`
				} `json:"brique"`
				Functional map[string]struct {
					Contract map[string]json.RawMessage `json:"transformation_contract"`
				} `json:"functional"`
			}
			if err := json.Unmarshal(raw, &descriptor); err != nil {
				t.Fatalf("%s: %v", path, err)
			}
			name := descriptor.Brique.CapName
			if name == "" {
				t.Fatalf("%s: no brique.cap_name", path)
			}
			root, ok := descriptor.Functional["#root"]
			if !ok {
				t.Fatalf("%s: no functional.#root", path)
			}
			for _, section := range []string{"invariants", "success", "failure"} {
				var lines []string
				if rawSection, ok := root.Contract[section]; ok {
					if err := json.Unmarshal(rawSection, &lines); err != nil {
						t.Fatalf("%s %s: %v", path, section, err)
					}
				}
				if len(lines) == 0 {
					t.Errorf("%s: transformation_contract.%s is empty", path, section)
				}
				for _, line := range lines {
					out[name] = append(out[name], coverageClause{section, line})
				}
			}
		}
	}
	return out
}

var commonGuaranteeLine = regexp.MustCompile(`^\* \*\*((?:EC|MG)-\d+) ·`)

// commonGuarantees reads the EC-n and MG-n identifiers of engine/README.md.
func commonGuarantees(t *testing.T) []coverageClause {
	t.Helper()
	raw, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	var out []coverageClause
	for _, line := range strings.Split(string(raw), "\n") {
		if m := commonGuaranteeLine.FindStringSubmatch(line); m != nil {
			out = append(out, coverageClause{"common", m[1]})
		}
	}
	if len(out) == 0 {
		t.Fatal("README.md states no common guarantee")
	}
	return out
}

const coversDirective = "//brique:covers "

// coverageDirectives parses every Go test file of the engine.
func coverageDirectives(t *testing.T) []coverageDirective {
	t.Helper()
	var out []coverageDirective
	fileSet := token.NewFileSet()
	err := filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path == "sandbox" || strings.HasPrefix(entry.Name(), ".") && path != "." {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fileSet, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		attached := map[*ast.Comment]bool{}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Doc == nil {
				continue
			}
			for _, comment := range fn.Doc.List {
				if !strings.HasPrefix(comment.Text, coversDirective) {
					continue
				}
				attached[comment] = true
				if !strings.HasPrefix(fn.Name.Name, "Test") || fn.Recv != nil {
					t.Errorf("%s: %s declares coverage but is not a test", path, fn.Name.Name)
					continue
				}
				capacity, prefix, _ := strings.Cut(strings.TrimPrefix(comment.Text, coversDirective), "|")
				out = append(out, coverageDirective{
					capacity: strings.TrimSpace(capacity), prefix: strings.TrimSpace(prefix),
					test: fn.Name.Name, file: filepath.ToSlash(path),
				})
			}
		}
		for _, group := range file.Comments {
			for _, comment := range group.List {
				if strings.HasPrefix(comment.Text, coversDirective) && !attached[comment] {
					t.Errorf("%s: a %q line is not in the doc comment of a test", path, strings.TrimSpace(coversDirective))
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEngineCapacityContractsAreCovered(t *testing.T) {
	matrix := loadCoverageMatrix(t)
	clauses := engineContractClauses(t)
	clauses["common"] = commonGuarantees(t)
	directives := coverageDirectives(t)

	entries := map[string]coverageEntry{"common": matrix.Common}
	for name, entry := range matrix.Capacities {
		if name == "common" {
			t.Fatal(`"common" is reserved for the common guarantees`)
		}
		entries[name] = entry
	}
	for name := range clauses {
		if name == "common" {
			continue
		}
		if _, ok := matrix.Capacities[name]; !ok {
			t.Errorf("%s: the capacity is missing from %s", name, coverageMatrixFile)
		}
	}
	for name := range matrix.Capacities {
		if _, ok := clauses[name]; !ok {
			t.Errorf("%s: %s names a capacity no descriptor declares", name, coverageMatrixFile)
		}
	}

	// matches reports the clauses of a capacity that start with prefix (EC-n and
	// MG-n are matched whole).
	matches := func(capacity, prefix string) []int {
		var out []int
		for i, clause := range clauses[capacity] {
			if capacity == "common" && clause.text == prefix || capacity != "common" && prefix != "" && strings.HasPrefix(clause.text, prefix) {
				out = append(out, i)
			}
		}
		return out
	}

	covered := map[string]map[int][]string{}
	declaredIn := map[string]map[string]bool{}
	for _, d := range directives {
		capacity, prefix := d.capacity, d.prefix
		if strings.HasPrefix(capacity, "EC-") || strings.HasPrefix(capacity, "MG-") {
			capacity, prefix = "common", d.capacity
		}
		if _, ok := clauses[capacity]; !ok {
			t.Errorf("%s %s: %q is not an engine capacity", d.file, d.test, d.capacity)
			continue
		}
		found := matches(capacity, prefix)
		if len(found) == 0 {
			t.Errorf("%s %s: %s | %q matches no clause of the contract (stale declaration)", d.file, d.test, capacity, prefix)
			continue
		}
		if covered[capacity] == nil {
			covered[capacity] = map[int][]string{}
			declaredIn[capacity] = map[string]bool{}
		}
		for _, i := range found {
			covered[capacity][i] = append(covered[capacity][i], d.test)
		}
		declaredIn[capacity][d.file] = true
	}

	totalGaps, totalClauses, totalCovered := 0, 0, 0
	var gapReport []string
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		entry := entries[name]
		if name != "common" {
			if entry.ContractTest == "" {
				t.Errorf("%s: no contract_test file", name)
			} else if _, err := os.Stat(entry.ContractTest); err != nil {
				t.Errorf("%s: contract_test %s: %v", name, entry.ContractTest, err)
			} else if !declaredIn[name][filepath.ToSlash(entry.ContractTest)] {
				t.Errorf("%s: %s declares no clause of the capacity", name, entry.ContractTest)
			}
		}
		listed := map[int]string{}
		for prefix, reason := range entry.AcceptedGaps {
			if strings.TrimSpace(reason) == "" {
				t.Errorf("%s: accepted gap %q has no reason", name, prefix)
			}
			found := matches(name, prefix)
			if len(found) == 0 {
				t.Errorf("%s: accepted gap %q matches no clause (stale)", name, prefix)
			}
			for _, i := range found {
				listed[i] = "accepted gap"
			}
		}
		for prefix, missing := range entry.Gaps {
			if strings.TrimSpace(missing) == "" {
				t.Errorf("%s: gap %q does not say what is missing", name, prefix)
			}
			found := matches(name, prefix)
			if len(found) == 0 {
				t.Errorf("%s: gap %q matches no clause (stale)", name, prefix)
			}
			for _, i := range found {
				if listed[i] != "" {
					t.Errorf("%s: %q is listed twice", name, clauses[name][i].text)
				}
				listed[i] = "gap"
				totalGaps++
				gapReport = append(gapReport, name+" · "+clauses[name][i].section+" · "+clauses[name][i].text)
			}
		}
		for i, clause := range clauses[name] {
			totalClauses++
			tests := covered[name][i]
			switch {
			case len(tests) > 0 && listed[i] != "":
				t.Errorf("%s: %q is covered by %v but still listed as %s", name, clause.text, tests, listed[i])
			case len(tests) > 0:
				totalCovered++
			case listed[i] == "":
				t.Errorf("%s %s: %q is neither covered by a test nor listed in %s", name, clause.section, clause.text, coverageMatrixFile)
			}
		}
	}
	t.Logf("engine capacity contracts: %d clauses, %d covered, %d gaps", totalClauses, totalCovered, totalGaps)
	for _, line := range gapReport {
		t.Logf("gap: %s", line)
	}
}
