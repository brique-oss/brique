/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"brique_engine/contracts/buildinfo"
)

// A browser starts the native host its registration names. The registration is written at association
// time; when the identity instance moves to another runtime (a Launcher update replaces its support
// directory and removes the old one), it must follow, or the extension reaches nothing.

// movedRuntime copies the fixture runtime to a new place, makes the store inspect any runtime where it
// lies, and returns the new place and the store.
func movedRuntime(t *testing.T, ui *WebUI) (string, Store) {
	t.Helper()
	store := ui.options.Store
	alpha, err := store.Get("alpha")
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(filepath.Dir(alpha.RuntimePath), "runtime-updated")
	if err := os.CopyFS(moved, os.DirFS(alpha.RuntimePath)); err != nil {
		t.Fatal(err)
	}
	inspect := store.InspectPackage
	store.InspectPackage = func(ctx context.Context, path string) (RuntimeInspection, error) {
		inspection, err := inspect(ctx, path)
		inspection.Directory = path
		return inspection, err
	}
	return moved, store
}

func chromeRegistrationHost(t *testing.T, data string) string {
	t.Helper()
	_, host := manifestOrigins(t, filepath.Join(filepath.Dir(data), "native", "chrome", browserNativeManifestFilename))
	return host
}

func TestARuntimeUpdateMovesTheNativeHostRegistrationOfTheIdentityInstance(t *testing.T) {
	ui, _, data, _ := browserFixture(t)
	moved, store := movedRuntime(t, ui)
	if _, err := store.SetBrowserAssociation(context.Background(), "chrome", []string{"alpha"}, "alpha"); err != nil {
		t.Fatal(err)
	}
	supervisor, err := NewSupervisor(SupervisorOptions{Store: store, RuntimeDirectory: filepath.Join(filepath.Dir(data), "discovery")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := supervisor.UpdateRuntime(context.Background(), "alpha", moved); err != nil {
		t.Fatal(err)
	}
	if host, want := chromeRegistrationHost(t, data), filepath.Join(moved, "bin", "brique-browser-host"); host != want {
		t.Fatalf("the registration names %s, not the native host of the current runtime %s", host, want)
	}
}

// A registration already left behind (the Launcher was updated before this fix) is repaired by a refresh,
// which the Launcher does when it starts.
func TestARefreshRepairsARegistrationLeftOnARemovedRuntime(t *testing.T) {
	ui, _, data, _ := browserFixture(t)
	moved, store := movedRuntime(t, ui)
	if _, err := store.SetBrowserAssociation(context.Background(), "chrome", []string{"alpha"}, "alpha"); err != nil {
		t.Fatal(err)
	}
	old := chromeRegistrationHost(t, data)
	if _, err := store.UpdateRuntime(context.Background(), "alpha", moved); err != nil {
		t.Fatal(err)
	}
	if chromeRegistrationHost(t, data) != old {
		t.Fatal("the store alone already moved the registration: this test no longer sets up a stale one")
	}
	if err := store.RefreshBrowserNativeHosts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if host := chromeRegistrationHost(t, data); !strings.HasPrefix(host, moved+string(filepath.Separator)) {
		t.Fatalf("after a refresh the registration still names %s", host)
	}
}

// With nothing associated, a refresh registers nothing.
func TestARefreshWithoutAssociationRegistersNothing(t *testing.T) {
	ui, _, data, _ := browserFixture(t)
	if err := ui.options.Store.RefreshBrowserNativeHosts(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(data), "native", "chrome", browserNativeManifestFilename)); err == nil {
		t.Fatal("a refresh registered a native host with nothing associated")
	}
}

// The extension folder the browser loads comes from the runtime too: a refresh prepares it again from the
// runtime the identity instance uses now.
func TestARefreshPreparesTheExtensionAgainFromTheCurrentRuntime(t *testing.T) {
	ui, _, data, _ := browserFixture(t)
	moved, store := movedRuntime(t, ui)
	if _, err := store.SetBrowserAssociation(context.Background(), "chrome", []string{"alpha"}, "alpha"); err != nil {
		t.Fatal(err)
	}
	worker := filepath.Join("lib", "browser-extension", "service-worker.js")
	if err := os.WriteFile(filepath.Join(moved, worker), []byte("// worker of the updated runtime"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateRuntime(context.Background(), "alpha", moved); err != nil {
		t.Fatal(err)
	}
	if err := store.RefreshBrowserNativeHosts(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(extensionFolder(data, "chrome"), "service-worker.js"))
	if err != nil || string(raw) != "// worker of the updated runtime" {
		t.Fatalf("the extension folder keeps the files of the former runtime: %q %v", raw, err)
	}
}

// A bare engine carries no browser bridge: an instance a browser is associated with keeps its runtime.
func TestAnInstanceAssociatedWithABrowserKeepsItsRuntimePackage(t *testing.T) {
	ui, _, _, _ := browserFixture(t)
	store := ui.options.Store
	store.Inspect = func(context.Context, string) (buildinfo.Info, error) {
		return buildinfo.Info{Format: buildinfo.Format, EngineVersion: "test", GoVersion: "go", OS: runtime.GOOS, Arch: runtime.GOARCH}, nil
	}
	if _, err := store.SetBrowserAssociation(context.Background(), "chrome", []string{"alpha"}, "alpha"); err != nil {
		t.Fatal(err)
	}
	engine := filepath.Join(t.TempDir(), "engine")
	if err := os.WriteFile(engine, []byte("engine"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpdateEngine(context.Background(), "alpha", engine); err == nil ||
		!strings.Contains(err.Error(), `instance "alpha" is associated with the chrome browser extension`) {
		t.Fatalf("a bare engine was accepted for an associated instance: %v", err)
	}
	if alpha, err := store.Get("alpha"); err != nil || alpha.RuntimePath == "" {
		t.Fatalf("the associated instance lost its runtime: %+v %v", alpha, err)
	}
	if _, err := store.UpdateEngine(context.Background(), "beta", engine); err != nil {
		t.Fatalf("an instance no browser is associated with may still take a bare engine: %v", err)
	}
}
