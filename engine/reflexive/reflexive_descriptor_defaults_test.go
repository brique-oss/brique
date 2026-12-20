/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package reflexive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// descriptorComment returns the _comment of one parameter of a capacity descriptor.
func descriptorComment(t *testing.T, capacity, parameter string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("capacity", capacity+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var found string
	var walk func(any)
	walk = func(node any) {
		switch value := node.(type) {
		case map[string]any:
			if entry, ok := value[parameter].(map[string]any); ok {
				if comment, ok := entry["_comment"].(string); ok && found == "" {
					found = comment
				}
			}
			for _, child := range value {
				walk(child)
			}
		case []any:
			for _, child := range value {
				walk(child)
			}
		}
	}
	var document any
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	walk(document)
	if found == "" {
		t.Fatalf("%s has no documented parameter %q", capacity, parameter)
	}
	return found
}

// documentedNumbers reads the numbers a pattern captures in a comment.
func documentedNumbers(t *testing.T, comment, pattern string) []int {
	t.Helper()
	match := regexp.MustCompile(pattern).FindStringSubmatch(comment)
	if match == nil {
		t.Fatalf("the descriptor no longer states %q: %s", pattern, comment)
	}
	numbers := make([]int, 0, len(match)-1)
	for _, text := range match[1:] {
		number, _ := strconv.Atoi(text)
		numbers = append(numbers, number)
	}
	return numbers
}

// The defaults and bounds a descriptor states are what an LLM or the editor builds a request
// from: each one is the constant the code uses (review X6-17, decision A of Lot 10).
func TestReflexiveDescriptorsStateTheDefaultsOfTheCode(t *testing.T) {
	cases := []struct {
		capacity, parameter, pattern string
		want                         []int
	}{
		{"read.structure", "depth", `(\d+) by default, at most (\d+)`, []int{defaultReadStructureDepth, maxReadStructureDepth}},
		{"read.structure", "max_per_path", `(\d+) by default, at most (\d+)`, []int{defaultReadStructurePerPath, maxReadStructurePerPath}},
		{"read.structure", "max_nodes", `default (\d+), at most (\d+)`, []int{defaultReadStructureNodes, maxReadStructureNodes}},
		{"meaning.query", "limit", `Defaults to (\d+); values above (\d+) are clamped to (\d+)`, []int{defaultMeaningQueryLimit, maxMeaningQueryLimit, maxMeaningQueryLimit}},
	}
	for _, c := range cases {
		got := documentedNumbers(t, descriptorComment(t, c.capacity, c.parameter), c.pattern)
		for index := range c.want {
			if got[index] != c.want[index] {
				t.Errorf("%s.%s states %v, the code uses %v", c.capacity, c.parameter, got, c.want)
				break
			}
		}
	}
}
