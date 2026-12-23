/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import "testing"

// The name of a new instance is the name of its folder: it must be one on Windows as on macOS and Linux.
func TestNewInstanceNameIsAFolderNameOnEverySystem(t *testing.T) {
	for _, name := range []string{"con", "nul", "aux", "prn.x", "lpt1", "notes.", "a..b"} {
		if validNewInstanceName(name) {
			t.Errorf("instance name %q must be refused", name)
		}
	}
	for _, name := range []string{"nico", "brique-onvps", "v2.lab", "console"} {
		if !validNewInstanceName(name) {
			t.Errorf("instance name %q must be accepted", name)
		}
	}
}
