// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package gateway

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

// Every connection the gateway opens is TLS 1.3 (engine/SECURITY.md D55): an MCP server or an OAuth endpoint that
// offers only TLS 1.2 is refused at the handshake, never downgraded.
func TestTheGatewayRefusesAServerOfferingOnlyTLS12(t *testing.T) {
	for _, maxVersion := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) }))
		server.TLS = &tls.Config{MaxVersion: maxVersion}
		server.StartTLS()
		endpoint, _ := url.Parse(server.URL)
		target := &Server{AllowPrivateNetwork: true, endpoint: endpoint}
		roots := server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs

		for name, client := range map[string]*http.Client{"server": newServerClient(target, nil), "oauth": newOAuthClient(target)} {
			var base *http.Transport
			switch transport := client.Transport.(type) {
			case *egressTransport:
				base = transport.base.(*http.Transport)
			case *oauthTransport:
				base = transport.base.(*http.Transport)
			}
			if base.TLSClientConfig == nil || base.TLSClientConfig.MinVersion != tls.VersionTLS13 {
				t.Fatalf("%s client: TLS minimum is not 1.3", name)
			}
			base.TLSClientConfig.RootCAs = roots
			response, err := client.Get(server.URL)
			if response != nil {
				_ = response.Body.Close()
			}
			if maxVersion == tls.VersionTLS12 && err == nil {
				t.Errorf("%s client accepted a TLS 1.2 server", name)
			}
			if maxVersion == tls.VersionTLS13 && err != nil {
				t.Errorf("%s client refused a TLS 1.3 server: %v", name, err)
			}
		}
		server.Close()
	}
}
