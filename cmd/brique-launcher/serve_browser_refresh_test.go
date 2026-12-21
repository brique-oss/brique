/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"brique_engine/launcher"
)

// The Launcher refreshes what the associated browsers use when it starts, since a Launcher update replaces
// the runtime they were registered with. The refresh is observed through its report: the association below
// names an identity instance that is not registered, which a refresh refuses (and stops there, far from
// any browser location).
func TestServeRefreshesTheBrowserRegistrationsWhenItStarts(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data")
	if err := os.MkdirAll(filepath.Join(data, "browser"), 0o700); err != nil {
		t.Fatal(err)
	}
	associations := `{"format":"` + launcher.BrowserAssociationsFormat + `","revision":1,"entries":[{"browser":"chrome",` +
		`"extension_id":"` + strings.Repeat("a", 32) + `","instances":["ghost"],"identity":"ghost"}]}`
	if err := os.WriteFile(filepath.Join(data, "browser", "associations.json"), []byte(associations), 0o600); err != nil {
		t.Fatal(err)
	}
	controlRuntime, err := os.MkdirTemp("/tmp", "brique-launcher-cli-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(controlRuntime) })
	serveDone := make(chan int, 1)
	var serveOutput, serveErrors bytes.Buffer
	go func() {
		serveDone <- run(context.Background(), []string{"--data-dir", data, "--runtime-dir", filepath.Join(filepath.Dir(data), "engine-runtime"),
			"--control-runtime-dir", controlRuntime, "serve", "--no-ui"}, &serveOutput, &serveErrors)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := launcher.CallLauncherControl(data, controlRuntime, launcher.LauncherControlRequest{Operation: "list"}); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("serve did not become ready: %s", serveErrors.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	var shutdownOutput, shutdownErrors bytes.Buffer
	if code := run(context.Background(), []string{"--data-dir", data, "--control-runtime-dir", controlRuntime, "shutdown"}, &shutdownOutput, &shutdownErrors); code != 0 {
		t.Fatalf("shutdown failed (%d): %s", code, shutdownErrors.String())
	}
	select {
	case <-serveDone:
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop")
	}
	want := `Browser native host registration not refreshed: the identity instance "ghost" of the chrome extension has no runtime package`
	if !strings.Contains(serveOutput.String(), want) {
		t.Fatalf("serve did not refresh the browser registrations when it started:\n%s", serveOutput.String())
	}
}
