/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// An Architect whose owner turned its optional tokens on answers 401 to the Launcher, which holds no token: it is
// running, so preparing the workspace goes on. A server that answers something else is not taken for one.
func TestAnArchitectThatAsksForATokenIsTakenAsRunning(t *testing.T) {
	protected := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "a bearer token is required", http.StatusUnauthorized)
	}))
	defer protected.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := checkArchitect(ctx, t.TempDir(), protected.URL+"/mcp"); err != nil {
		t.Fatalf("a token-protected Architect was refused: %v", err)
	}
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	defer broken.Close()
	if err := checkArchitect(ctx, t.TempDir(), broken.URL+"/mcp"); err == nil {
		t.Fatal("a failing server was taken for the Architect")
	}
}
