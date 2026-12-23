/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package filesystem

import (
	"strings"
	"testing"
)

func TestWindowsLongPathExtendsOnlyWhatNeedsIt(t *testing.T) {
	deep := `C:\Users\a\Brique\brique-nico\root\` + strings.Repeat(`context\`, 30) + `functional.json`
	if got := WindowsLongPath(deep); got != `\\?\`+deep {
		t.Fatalf("a deep absolute path must be extended: %q", got)
	}
	share := `\\nas\share\` + strings.Repeat(`context\`, 30) + `f.json`
	if got := WindowsLongPath(share); got != `\\?\UNC\nas\share\`+strings.Repeat(`context\`, 30)+`f.json` {
		t.Fatalf("a long network path: %q", got)
	}
	mixed := `C:/Users/a/` + strings.Repeat("context/", 30) + "f.json"
	if got := WindowsLongPath(mixed); !strings.HasPrefix(got, `\\?\C:\Users\a\`) || strings.Contains(got, "/") {
		t.Fatalf("the extended form takes backslashes only: %q", got)
	}
	for _, unchanged := range []string{`C:\Users\a\f.json`, `\\?\` + deep, strings.Repeat(`context\`, 40)} {
		if got := WindowsLongPath(unchanged); got != unchanged {
			t.Fatalf("%q must stay unchanged, got %q", unchanged, got)
		}
	}
}
