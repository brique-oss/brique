/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestArchitectProbeRejectsAnotherInstanceOnTheSamePort(t *testing.T) {
	contextDir := t.TempDir()
	server := mcp.NewServer(&mcp.Implementation{Name: "brique", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{
		Name:        "brique.bootstrap",
		InputSchema: map[string]any{"type": "object"},
	}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		path := filepath.Join(contextDir, "matter", "brique_framework.md")
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{
			Text: "Read the whole Brique framework before any call to `brique`: " + path,
		}}}, nil
	})
	httpServer := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, nil))
	defer httpServer.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := checkArchitect(ctx, contextDir, httpServer.URL); err != nil {
		t.Fatalf("the selected instance should be ready: %v", err)
	}
	if err := checkArchitect(ctx, t.TempDir(), httpServer.URL); !errors.Is(err, errOtherArchitect) {
		t.Fatalf("the same listener should be rejected for another instance: %v", err)
	}
}
