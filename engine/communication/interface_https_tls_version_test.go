/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package comm

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// D55: the engine's HTTPS client refuses a peer that offers only TLS 1.2, and accepts one that offers TLS 1.3.
func TestTheEngineHTTPSClientRefusesAPeerOfferingOnlyTLS12(t *testing.T) {
	machine := t.TempDir()
	tlsDirectory := filepath.Join(machine, "tls")
	peerCert, peerKey := filepath.Join(t.TempDir(), "cert.pem"), filepath.Join(t.TempDir(), "key.pem")
	writeSelfSigned(t, peerCert, peerKey, "peer.example")
	pair, err := tls.LoadX509KeyPair(peerCert, peerKey)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(peerCert)
	if err := os.MkdirAll(tlsDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tlsDirectory, "trusted.pem"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, maxVersion := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
		server.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MaxVersion: maxVersion}
		server.StartTLS()
		rt, err := newHTTPSInterfaceRuntimeIn(InterfaceCfg{Name: "outerCtx", Type: "outerCtx", Driver: "https", Config: map[string]any{
			"egress_enabled": true, "path": "/brique", "tls_server_name": "peer.example"}}, machine)
		if err != nil {
			t.Fatal(err)
		}
		response, err := rt.Impl.(*HttpsInterface).httpClient().Get(server.URL)
		if err == nil {
			_ = response.Body.Close()
		}
		server.Close()
		if maxVersion == tls.VersionTLS12 && err == nil {
			t.Fatal("a peer offering only TLS 1.2 was accepted")
		}
		if maxVersion == tls.VersionTLS13 && err != nil {
			t.Fatalf("a TLS 1.3 peer was refused: %v", err)
		}
	}
}

// D55: the engine's HTTPS server refuses a client that offers only TLS 1.2, and accepts one that offers TLS 1.3.
func TestTheEngineHTTPSServerRefusesAClientOfferingOnlyTLS12(t *testing.T) {
	machine := t.TempDir()
	tlsDirectory := filepath.Join(machine, "tls")
	writeSelfSigned(t, filepath.Join(tlsDirectory, "cert.pem"), filepath.Join(tlsDirectory, "key.pem"), "alice.example")
	rt, err := newHTTPSInterfaceRuntimeIn(InterfaceCfg{Name: "outerCtx", Type: "outerCtx", Driver: "https", Config: map[string]any{
		"ingress_enabled": true, "addr": "127.0.0.1:0", "path": "/brique"}}, machine)
	if err != nil {
		t.Fatal(err)
	}
	h := rt.Impl.(*HttpsInterface)
	if err := h.Start(); err != nil {
		t.Fatal(err)
	}
	defer h.listener.Close()
	go func() {
		for {
			connection, err := h.listener.Accept()
			if err != nil {
				return
			}
			_ = connection.(*tls.Conn).Handshake()
			_ = connection.Close()
		}
	}()
	raw, _ := os.ReadFile(filepath.Join(tlsDirectory, "cert.pem"))
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(raw)
	for _, maxVersion := range []uint16{tls.VersionTLS12, tls.VersionTLS13} {
		connection, err := tls.Dial("tcp", h.listener.Addr().String(), &tls.Config{RootCAs: roots, ServerName: "alice.example", MaxVersion: maxVersion})
		if err == nil {
			_ = connection.Close()
		}
		if maxVersion == tls.VersionTLS12 && err == nil {
			t.Fatal("a client offering only TLS 1.2 was accepted")
		}
		if maxVersion == tls.VersionTLS13 && err != nil {
			t.Fatalf("a TLS 1.3 client was refused: %v", err)
		}
	}
}
