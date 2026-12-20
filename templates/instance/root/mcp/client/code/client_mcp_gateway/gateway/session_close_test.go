// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A server that does not answer the close of its session must not hold the stop of the gateway: the engine kills the
// wrapper 3 s after wrapper_stop.
func TestAServerThatIgnoresTheSessionCloseDoesNotHoldTheStop(t *testing.T) {
	server := mcp.NewServer(&mcp.Implementation{Name: "mute", Version: "0"}, nil)
	mcp.AddTool(server, &mcp.Tool{Name: "echo", Description: "Echo a text."}, func(_ context.Context, _ *mcp.CallToolRequest, in textIn) (*mcp.CallToolResult, none, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: in.Text}}}, none{}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{JSONResponse: true})
	release := make(chan struct{})
	mute := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			<-release // never answers the close of the session while the test runs
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(mute.Close)
	t.Cleanup(func() { close(release) })
	f := newFixture(t, mute.URL)
	f.open(nil)
	f.project("local") // connects the session
	started := time.Now()
	f.gw.Close()
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("the gateway took %v to close, want less than 2 s", elapsed)
	}
}
