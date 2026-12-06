/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWebUILocalInstanceAliasLifecycle(t *testing.T) {
	store, root, engine := testStore(t)
	ctx := context.Background()
	security := filepath.Join(filepath.Dir(root), "security")
	if err := os.Mkdir(security, 0o700); err != nil {
		t.Fatal(err)
	}
	original, err := store.Add(ctx, AddOptions{Alias: "demo", RootPath: root, EnginePath: engine, SecurityDirectory: security, Autostart: true})
	if err != nil {
		t.Fatal(err)
	}
	otherRoot := filepath.Join(filepath.Dir(root), "other")
	if err := os.Mkdir(otherRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add(ctx, AddOptions{Alias: "taken", RootPath: otherRoot, EnginePath: engine}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.remotes(func(entries *[]remoteDeployment) error {
		*entries = append(*entries, remoteDeployment{ID: "remote-id", Alias: "remote-alias", Source: "demo"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	const extensionID = "abcdefghijklmnopabcdefghijklmnop"
	if err := store.updateBrowserAssociations(func(associations *BrowserAssociations) {
		associations.Entries = []BrowserAssociation{
			{Browser: "chrome", ExtensionID: extensionID, Instances: []string{"demo", "taken"}, Identity: "demo"},
			{Browser: "firefox", ExtensionID: FirefoxExtensionID, Instances: []string{"demo", "taken"}, Identity: "taken"},
		}
	}); err != nil {
		t.Fatal(err)
	}
	logDir := filepath.Join(store.Directory, "logs", "demo")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "keep.log"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	publication := filepath.Join(publicationFolder(store.Directory, "demo"), "generation")
	if err := os.MkdirAll(publication, 0o700); err != nil {
		t.Fatal(err)
	}
	record := PublicationRecord{Directory: publication, PublicationID: "spub1_" + strings.Repeat("a", 43)}
	if err := writePublicationRecord(store.Directory, "demo", record); err != nil {
		t.Fatal(err)
	}
	// The alias operation must preserve an existing association without rebuilding the publication.
	if err := store.withLock(func(registry *Registry) error {
		registry.Instances[0].PublicationPath = publication
		registry.Instances[0].PublicationID = record.PublicationID
		return store.write(*registry)
	}); err != nil {
		t.Fatal(err)
	}
	supervisor, err := NewSupervisor(SupervisorOptions{Store: store, RuntimeDirectory: shortControlDirectory(t)})
	if err != nil {
		t.Fatal(err)
	}
	controlDirectory := shortControlDirectory(t)
	server, err := StartLauncherControl(supervisor, controlDirectory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	ui, err := StartWebUI(WebUIOptions{Store: store, DataDirectory: store.Directory, ControlRuntimeDirectory: controlDirectory})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ui.Close() })
	headers := map[string]string{"Content-Type": "application/json"}
	request := func(method, path, body string, status int) {
		t.Helper()
		response, output := webUIRequest(t, ui, method, path, ui.token, headers, body)
		if response.StatusCode != status {
			t.Fatalf("%s %s: got %d %s, want %d", method, path, response.StatusCode, output, status)
		}
	}
	request("POST", "/api/instances/demo/rename", `{"alias":"../bad"}`, http.StatusBadRequest)
	request("POST", "/api/instances/demo/rename", `{"alias":"taken"}`, http.StatusConflict)
	done := make(chan struct{})
	supervisor.mu.Lock()
	supervisor.entries["demo"] = &supervisedProcess{done: done}
	supervisor.mu.Unlock()
	request("POST", "/api/instances/demo/rename", `{"alias":"renamed"}`, http.StatusConflict)
	request("DELETE", "/api/instances/demo", "", http.StatusConflict)
	close(done)
	request("POST", "/api/instances/demo/rename", `{"alias":"renamed"}`, http.StatusOK)
	if _, err := store.Get("demo"); err == nil {
		t.Fatal("old alias still registered")
	}
	renamed, err := store.Get("renamed")
	renamedPublication := filepath.Join(publicationFolder(store.Directory, "renamed"), "generation")
	if err != nil || renamed.RootPath != original.RootPath || renamed.RootObject != original.RootObject ||
		renamed.SecurityDirectory != original.SecurityDirectory || renamed.SecurityObject == nil || *renamed.SecurityObject != *original.SecurityObject ||
		renamed.EnginePath != original.EnginePath || renamed.Autostart != original.Autostart ||
		renamed.PublicationID != record.PublicationID || renamed.PublicationPath != renamedPublication {
		t.Fatalf("instance changed beyond the alias: %+v, %v", renamed, err)
	}
	if updatedRecord, ok := readPublicationRecord(store.Directory, "renamed"); !ok || updatedRecord.Directory != renamedPublication {
		t.Fatalf("publication record after rename: %+v, found %t", updatedRecord, ok)
	}
	if association, err := store.associationFor(extensionID); err != nil || association.Identity != "renamed" {
		t.Fatalf("browser association after rename: %+v, %v", association, err)
	}
	if remote, err := store.remote("remote-id"); err != nil || remote.Alias != "remote-alias" || remote.Source != "renamed" {
		t.Fatalf("deployment source after rename: %+v, %v", remote, err)
	}
	request("DELETE", "/api/instances/renamed", "", http.StatusOK)
	if _, err := store.Get("renamed"); err == nil {
		t.Fatal("removed alias still registered")
	}
	if _, err := store.associationFor(extensionID); err == nil {
		t.Fatal("browser retained its removed identity")
	}
	if association, err := store.associationFor(FirefoxExtensionID); err != nil || association.Identity != "taken" || len(association.Instances) != 1 {
		t.Fatalf("second browser association after removal: %+v, %v", association, err)
	}
	if remote, err := store.remote("remote-id"); err != nil || remote.Alias != "remote-alias" || remote.Source != "" {
		t.Fatalf("deployment source after removal: %+v, %v", remote, err)
	}
	for _, path := range []string{root, filepath.Join(store.Directory, "logs", "renamed", "keep.log"), renamedPublication} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("instance data missing at %s: %v", path, err)
		}
	}
}
