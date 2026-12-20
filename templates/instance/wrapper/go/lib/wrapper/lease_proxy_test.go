// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package wrapper

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// A Matter lease goes straight to the engine, never through a proxy of the environment: its URL carries a one-shot token
// (Wrapper.md section 14.1, vector V13). Go already leaves the loopback out of the environment's proxy; an engine reached
// by name must be left out too.
func TestALeaseNeverGoesThroughAProxyOfTheEnvironment(t *testing.T) {
	var seen atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seen.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
		t.Setenv(name, proxy.URL)
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "context.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BRIQUE_CTX_DIR", root)
	t.Setenv("BRIQUE_CTX_ID", "/root")
	t.Setenv("BRIQUE_WRAPPER_NAME", "lease_proxy")
	service, err := NewTransitService(NewRuntime())
	if err != nil {
		t.Fatal(err)
	}
	clients := map[string]*http.Client{
		"matter client": newMatterClient(nil, "/ctx").http,
		"transit":       service.httpClient,
	}
	request, _ := http.NewRequest(http.MethodGet, "http://engine.invalid/lease?tok=one-shot", nil)
	for name, client := range clients {
		transport, ok := client.Transport.(*http.Transport)
		if !ok || transport.Proxy != nil {
			t.Fatalf("%s: the lease client must have its own transport without proxy", name)
		}
		if response, err := client.Do(request); err == nil {
			response.Body.Close()
		}
	}
	if seen.Load() != 0 {
		t.Fatalf("a lease went through the proxy of the environment (%d requests)", seen.Load())
	}
}
