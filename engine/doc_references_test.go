/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package engine

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The documentation names things the code has: tests that prove a claim, operations of the local
// control, commands of the binaries. These tests read the names back from the documents and look
// for them in the code, so that a rename or a removal that forgets the document fails here
// (review, decision A of Lot 10). They are modelled on TestSecurityDocCapacityMatrixIsCurrent.

const repositoryRoot = ".."

func readDocument(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repositoryRoot, path))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// section returns the text of a document from one heading to the next heading of the same level.
func section(t *testing.T, text, heading string) string {
	t.Helper()
	start := strings.Index(text, heading+"\n")
	if start < 0 {
		t.Fatalf("no section %q", heading)
	}
	level := heading[:strings.Index(heading, " ")+1]
	rest := text[start+len(heading):]
	if end := strings.Index(rest, "\n"+level); end >= 0 {
		rest = rest[:end]
	}
	return rest
}

// goTestNames lists every Go test function of the repository.
func goTestNames(t *testing.T) map[string]bool {
	t.Helper()
	declaration := regexp.MustCompile(`(?m)^func (Test\w+)\(`)
	names := map[string]bool{}
	err := filepath.WalkDir(repositoryRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case ".git", "node_modules", "target", "dist", "out":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, match := range declaration.FindAllStringSubmatch(string(raw), -1) {
			names[match[1]] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// A cited name is a test, or the stem of tests named stem_<more> (the N5 and N7 families);
// "`X_01` to `_11`" cites the whole numbered range.
func citedTestExists(name string, tests map[string]bool) bool {
	if tests[name] {
		return true
	}
	for test := range tests {
		if strings.HasPrefix(test, name+"_") {
			return true
		}
	}
	return false
}

func TestSecurityDocProofsNameRealTests(t *testing.T) {
	proofs := section(t, readDocument(t, "engine/SECURITY.md"), "### 12.1 What is proven")
	tests := goTestNames(t)
	cited := regexp.MustCompile("`(Test\\w+)`").FindAllStringSubmatch(proofs, -1)
	if len(cited) < 50 {
		t.Fatalf("only %d tests cited in §12.1: the section moved or changed form", len(cited))
	}
	var missing []string
	for _, match := range cited {
		if !citedTestExists(match[1], tests) {
			missing = append(missing, match[1])
		}
	}
	ranges := regexp.MustCompile("`(Test\\w+?)_(\\d+)`(?:\\s*to\\s*|[^`]*?to `)`?_(\\d+)`").FindAllStringSubmatch(proofs, -1)
	for _, match := range ranges {
		first, _ := strconv.Atoi(match[2])
		last, _ := strconv.Atoi(match[3])
		for number := first; number <= last; number++ {
			name := match[1] + "_" + strconv.Itoa(number)
			if number < 10 {
				name = match[1] + "_0" + strconv.Itoa(number)
			}
			if !citedTestExists(name, tests) {
				missing = append(missing, name)
			}
		}
	}
	if len(missing) != 0 {
		sort.Strings(missing)
		t.Fatalf("SECURITY.md §12.1 cites tests that do not exist: %v", missing)
	}
}

// controlVocabulary reads the operations and the error codes of the local control from its code.
func controlVocabulary(t *testing.T) (operations, errorCodes map[string]bool) {
	t.Helper()
	path := filepath.Join("localruntime", "control.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	operations, errorCodes = map[string]bool{}, map[string]bool{}
	literal := func(expression ast.Expr) (string, bool) {
		basic, ok := expression.(*ast.BasicLit)
		if !ok || basic.Kind != token.STRING {
			return "", false
		}
		value, err := strconv.Unquote(basic.Value)
		return value, err == nil
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch value := node.(type) {
		case *ast.ValueSpec:
			for index, name := range value.Names {
				if strings.HasPrefix(name.Name, "Operation") && index < len(value.Values) {
					if text, ok := literal(value.Values[index]); ok {
						operations[text] = true
					}
				}
			}
		case *ast.KeyValueExpr:
			if key, ok := value.Key.(*ast.Ident); ok && key.Name == "ErrorCode" {
				if text, ok := literal(value.Value); ok {
					errorCodes[text] = true
				}
			}
		case *ast.AssignStmt:
			for index, left := range value.Lhs {
				selector, ok := left.(*ast.SelectorExpr)
				if !ok || selector.Sel.Name != "ErrorCode" || index >= len(value.Rhs) {
					continue
				}
				if text, ok := literal(value.Rhs[index]); ok {
					errorCodes[text] = true
				}
			}
		}
		return true
	})
	if len(operations) == 0 || len(errorCodes) == 0 {
		t.Fatal("found no operation or error code in localruntime/control.go")
	}
	return operations, errorCodes
}

func TestReadmeLocalControlIsTheCode(t *testing.T) {
	readme := readDocument(t, "engine/README.md")
	start := strings.Index(readme, "serves `brique.local-control/1`")
	end := strings.Index(readme, "The default Unix directory")
	if start < 0 || end < start {
		t.Fatal("engine/README.md no longer describes the local control")
	}
	paragraph := readme[start:end]
	documented := map[string]bool{}
	for _, match := range regexp.MustCompile("`([a-z_]+)`").FindAllStringSubmatch(paragraph, -1) {
		documented[match[1]] = true
	}
	operations, errorCodes := controlVocabulary(t)
	fields := map[string]bool{"peer": true, "endpoint": true, "error_code": true}
	for name := range documented {
		if !operations[name] && !errorCodes[name] && !fields[name] {
			t.Errorf("the README names %q, which the local control does not have", name)
		}
	}
	for name := range operations {
		if !documented[name] {
			t.Errorf("the README does not describe the operation %q", name)
		}
	}
	for name := range errorCodes {
		if !documented[name] {
			t.Errorf("the README does not describe the error code %q", name)
		}
	}
}

// usageCommands reads the command words of the usage text of a binary: each usage line gives
// the words before its first argument (`instance add`, `tls trust`).
func usageCommands(t *testing.T, path, program string) [][]string {
	t.Helper()
	source := readDocument(t, path)
	match := regexp.MustCompile("(?s)const usage = `(.*?)`").FindStringSubmatch(source)
	if match == nil {
		t.Fatalf("%s has no usage text", path)
	}
	word := regexp.MustCompile(`^[a-z][a-z-]*$`)
	var commands [][]string
	for _, line := range strings.Split(match[1], "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), program))
		for strings.HasPrefix(line, "[") {
			depth, cut := 0, len(line)
			for index, char := range line {
				if char == '[' {
					depth++
				} else if char == ']' {
					depth--
					if depth == 0 {
						cut = index + 1
						break
					}
				}
			}
			line = strings.TrimSpace(line[cut:])
		}
		var words []string
		for _, field := range strings.Fields(line) {
			if !word.MatchString(field) {
				break
			}
			words = append(words, field)
		}
		if len(words) != 0 {
			commands = append(commands, words)
		}
	}
	return commands
}

// documentedCommands reads the command lines of a program in the code blocks of a document.
func documentedCommands(text, program string) map[string][]string {
	line := regexp.MustCompile(`^(?:\./bin/|.*\|\s*)?` + regexp.QuoteMeta(program) + `\s+(.*)$`)
	word := regexp.MustCompile(`^[a-z][a-z-]*$`)
	commands := map[string][]string{}
	inBlock := false
	for _, raw := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") {
			inBlock = !inBlock
			continue
		}
		match := line.FindStringSubmatch(trimmed)
		if !inBlock || match == nil {
			continue
		}
		fields := strings.Fields(match[1])
		var words []string
		for index := 0; index < len(fields); index++ {
			if strings.HasPrefix(fields[index], "--") {
				if !strings.Contains(fields[index], "=") {
					index++
				}
				continue
			}
			if !word.MatchString(fields[index]) {
				break
			}
			words = append(words, fields[index])
		}
		commands[trimmed] = words
	}
	return commands
}

func TestDocumentedCommandsExist(t *testing.T) {
	programs := []struct{ program, source string }{
		{"brique-launcher", "cmd/brique-launcher/main.go"},
		{"brique-sec", "cmd/brique-sec/main.go"},
	}
	documents := []string{"engine/README.md", "engine/SECURITY.md", "docs/guide.md", "templates/instance/README.md"}
	checked := 0
	for _, program := range programs {
		usage := usageCommands(t, program.source, program.program)
		for _, document := range documents {
			for line, words := range documentedCommands(readDocument(t, document), program.program) {
				checked++
				found := false
				for _, command := range usage {
					if len(command) <= len(words) && strings.Join(words[:len(command)], " ") == strings.Join(command, " ") {
						found = true
						break
					}
				}
				if !found {
					t.Errorf("%s documents a command %s does not have: %s", document, program.program, line)
				}
			}
		}
	}
	if checked < 40 {
		t.Fatalf("only %d documented commands found: the documents changed form", checked)
	}
}
