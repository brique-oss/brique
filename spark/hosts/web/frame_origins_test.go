// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package webhost

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"brique_engine/contracts/publication"
)

// writeFramedPublication publishes a root UI that declares frameOrigins and a second UI that declares none.
func writeFramedPublication(t *testing.T, frameOrigins []string) (string, string) {
	t.Helper()
	directory := testPublication(t)
	root, _ := json.Marshal(publication.Bootstrap{
		Format: publication.BootstrapFormat, ContextPath: "/root", ChildContextPaths: []string{"/root/app"},
		UIName: "main", UIAddressPrefix: "@ui_main", RootContextID: "/root",
		RootViewName: "Root", RootViewPath: "/assets/app.abcdef12.js", AdapterName: "react", FrameOrigins: frameOrigins,
	})
	if err := os.WriteFile(filepath.Join(directory, "bootstrap.json"), root, 0o600); err != nil {
		t.Fatal(err)
	}
	token := "ui1_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	route := "/ui/" + token + "/"
	if err := os.MkdirAll(filepath.Join(directory, "ui", token), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "ui", token, "index.html"), []byte("<!doctype html><main>child</main>"), 0o600); err != nil {
		t.Fatal(err)
	}
	child, _ := json.Marshal(publication.Bootstrap{
		Format: publication.BootstrapFormat, ContextPath: "/root/child", ChildContextPaths: []string{},
		UIName: "child", UIAddressPrefix: "@ui_child", RootContextID: "/root/child",
		RootViewName: "Child", RootViewPath: "/assets/app.abcdef12.js", AdapterName: "react",
	})
	if err := os.WriteFile(filepath.Join(directory, "ui", token, "bootstrap.json"), child, 0o600); err != nil {
		t.Fatal(err)
	}
	catalog, _ := json.Marshal(publication.UICatalog{Format: publication.UICatalogFormat, Entries: []publication.UICatalogEntry{
		{ContextPath: "/root", UIName: "main", URL: "/", Bootstrap: "/bootstrap.json"},
		{ContextPath: "/root/child", UIName: "child", URL: route, Bootstrap: route + "bootstrap.json"},
	}})
	if err := os.WriteFile(filepath.Join(directory, publication.UICatalogName), catalog, 0o600); err != nil {
		t.Fatal(err)
	}
	rewriteTestManifest(t, directory, publication.Format, publication.UICatalogName)
	return directory, route
}

func frameSource(t *testing.T, url string) string {
	t.Helper()
	response, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	for _, directive := range strings.Split(response.Header.Get("Content-Security-Policy"), ";") {
		if directive = strings.TrimSpace(directive); strings.HasPrefix(directive, "frame-src") {
			return directive
		}
	}
	return ""
}

// A UI shows in a frame only the origins it declares; the other UIs of the publication still refuse every frame.
func TestAUIFramesOnlyTheOriginsItDeclares(t *testing.T) {
	directory, route := writeFramedPublication(t, []string{"https://www.youtube-nocookie.com"})
	server, err := Start(Config{PublicationDirectory: directory})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close(context.Background()) })
	for _, page := range []string{"", "index.html"} {
		if got := frameSource(t, server.URL()+page); got != "frame-src https://www.youtube-nocookie.com" {
			t.Fatalf("root UI /%s: got %q", page, got)
		}
	}
	if got := frameSource(t, server.URL()+strings.TrimPrefix(route, "/")); got != "" {
		t.Fatalf("a UI without frame origins: got %q", got)
	}
}

// A publication whose UI declares an invalid frame origin is refused.
func TestAnInvalidFrameOriginRefusesThePublication(t *testing.T) {
	for _, origins := range [][]string{
		{"http://www.youtube-nocookie.com"}, {"https://*.youtube.com"}, {"https://www.youtube.com/embed"},
		{"https://WWW.YOUTUBE.COM"}, {"https://a.example", "https://a.example"}, {"https://a.example:99999"},
	} {
		directory, _ := writeFramedPublication(t, origins)
		if _, err := publication.Load(directory); err == nil || !strings.Contains(err.Error(), "frame origins") {
			t.Fatalf("%v: got %v", origins, err)
		}
	}
}
