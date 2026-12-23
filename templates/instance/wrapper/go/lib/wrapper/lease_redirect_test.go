// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package wrapper

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

const leaseToken = "one-shot-lease-token-0123456789"

func leaseTransit(t *testing.T) *TransitService {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "context.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BRIQUE_CTX_DIR", root)
	t.Setenv("BRIQUE_CTX_ID", "/root")
	t.Setenv("BRIQUE_WRAPPER_NAME", "lease_redirect")
	service, err := NewTransitService(NewRuntime())
	if err != nil {
		t.Fatal(err)
	}
	return service
}

// A lease is answered by the engine itself: a redirect is refused as any status outside 2xx, never followed (as in
// every runtime), so the token never reaches another address.
func TestALeaseNeverFollowsARedirect(t *testing.T) {
	var followed atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/elsewhere" {
			followed.Add(1)
			_, _ = w.Write([]byte(`{}`))
			return
		}
		http.Redirect(w, r, "/elsewhere", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	handle := map[string]any{"kind": "http", "base_url": server.URL, "path": "/lease", "tok": leaseToken}

	_, _, err := newMatterClient(nil, "/ctx").text(handle)
	if err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Fatalf("matter read: got %v, want the redirect refused", err)
	}
	service := leaseTransit(t)
	if _, err := service.httpGet(handle, 1<<10); err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Fatalf("transit download: got %v", err)
	}
	if _, err := service.httpPut(handle, []byte("x")); err == nil || !strings.Contains(err.Error(), "HTTP 307") {
		t.Fatalf("transit upload: got %v", err)
	}
	if followed.Load() != 0 {
		t.Fatalf("a redirect was followed %d times", followed.Load())
	}
}

// An error of a lease never repeats its URL: the URL carries the token.
func TestALeaseErrorNeverCarriesTheToken(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := "http://" + listener.Addr().String()
	listener.Close()
	service := leaseTransit(t)
	for name, base := range map[string]string{"refused": closed, "bad host": "http://engine.invalid", "bad URL": "http://[::1"} {
		handle := map[string]any{"kind": "http", "base_url": base, "path": "/lease", "tok": leaseToken}
		errs := map[string]error{}
		_, _, errs["matter read"] = newMatterClient(nil, "/ctx").text(handle)
		_, errs["transit download"] = service.httpGet(handle, 1<<10)
		_, errs["transit upload"] = service.httpPut(handle, []byte("x"))
		for what, err := range errs {
			if err == nil {
				t.Fatalf("%s, %s: no error", name, what)
			}
			if strings.Contains(err.Error(), leaseToken) || strings.Contains(err.Error(), "/lease") {
				t.Fatalf("%s, %s: the error repeats the lease URL: %v", name, what, err)
			}
		}
	}
}
