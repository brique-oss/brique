/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package trust

import "testing"

// A ceiling bounds an admission to a context and its subtree, never to a context whose name merely starts the same.
func TestCeilingIsAContextAndItsSubtree(t *testing.T) {
	for ceiling, cases := range map[string]map[string]bool{
		"/root":   {"/root": true, "/root/a": true, "/root/a/b": true, "/rootfoo": false, "/roo": false},
		"/root/a": {"/root/a": true, "/root/a/b": true, "/root/ab": false, "/root": false},
		"":        {"/root": true, "/rootfoo": true},
	} {
		admission := Admission{ceiling: ceiling}
		for path, want := range cases {
			if got := admission.withinCeiling(path); got != want {
				t.Fatalf("ceiling %q, %q: %v, want %v", ceiling, path, got, want)
			}
		}
	}
}
