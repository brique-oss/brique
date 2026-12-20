/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"os"
	"path/filepath"
	"testing"
)

// The Launcher offers to move a local instance to the runtime package it carries when the instance runs from
// another package or from a bare engine, never a prepared instance, and never when it carries no package.
func TestRuntimeUpdateAvailable(t *testing.T) {
	bundled := t.TempDir()
	if err := os.WriteFile(filepath.Join(bundled, RuntimeManifestName), []byte(`{"runtime_id":"brt1_new"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	ui := &WebUI{}
	ui.options.Creation.runtime = bundled

	cases := []struct {
		name     string
		instance Instance
		want     bool
	}{
		{"same package", Instance{RuntimePath: "/support/new/runtime/bundled", RuntimeID: "brt1_new"}, false},
		{"another package", Instance{RuntimePath: "/support/old/runtime/bundled", RuntimeID: "brt1_old"}, true},
		{"bare engine", Instance{EnginePath: "/repo/bin/brique"}, true},
		{"prepared", Instance{RuntimePath: "/prepared/runtime", RuntimeID: "brt1_old", Prepared: &PreparedProfile{}}, false},
	}
	for _, c := range cases {
		if got := ui.runtimeUpdateAvailable(c.instance); got != c.want {
			t.Errorf("%s: runtimeUpdateAvailable = %v, want %v", c.name, got, c.want)
		}
	}

	none := &WebUI{}
	if none.runtimeUpdateAvailable(Instance{RuntimePath: "/support/old/runtime/bundled", RuntimeID: "brt1_old"}) {
		t.Error("a Launcher that carries no runtime package must offer no update")
	}
	unreadable := &WebUI{}
	unreadable.options.Creation.runtime = t.TempDir()
	if unreadable.runtimeUpdateAvailable(Instance{EnginePath: "/repo/bin/brique"}) {
		t.Error("a Launcher whose runtime manifest cannot be read must offer no update")
	}
}
