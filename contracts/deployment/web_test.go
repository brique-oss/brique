package deployment

import (
	"strings"
	"testing"
)

func TestTLSProfilesAndOptionalRoutes(t *testing.T) {
	web := &Web{Profile: "private", PublicOrigin: "https://demo.example.test", TrustedProxy: "caddy"}
	if err := web.ValidateBindIP("192.168.1.2"); err != nil {
		t.Fatal(err)
	}
	if err := web.ValidateBindIP("0.0.0.0"); err == nil {
		t.Fatal("private TLS accepted an all-interfaces bind")
	}
	config, err := Caddyfile(web)
	if err != nil || !strings.Contains(config, "tls internal {\n\t\tprotocols tls1.3\n\t}") || !strings.Contains(config, "strict_sni_host") ||
		strings.Contains(config, "default_sni") ||
		!strings.Contains(config, "handle /mcp {\n\t\trespond 404") ||
		!strings.Contains(config, "handle /brique/msg {\n\t\trespond 404") {
		t.Fatalf("unexpected private profile: %v\n%s", err, config)
	}
	web.Profile, web.RemoteMCP, web.IdentifiedBrowser = "server", true, true
	config, err = Caddyfile(web)
	if err != nil || !strings.Contains(config, "disable_http_challenge") || !strings.Contains(config, "tls {\n\t\tprotocols tls1.3\n") ||
		!strings.Contains(config, "reverse_proxy "+MCPLoopback) ||
		!strings.Contains(config, "header_up Host "+MCPLoopback) ||
		!strings.Contains(config, "rewrite * /brique/descriptor") ||
		!strings.Contains(config, "handle /brique/msg {\n\t\trespond 404") {
		t.Fatalf("optional routes must be independent: %v\n%s", err, config)
	}
	for _, invalid := range []string{"https://localhost", "https://demo.example.test:8443", "https://*.example.test", "https://demo.example.test/#fragment"} {
		web.PublicOrigin = invalid
		if _, err := Caddyfile(web); err == nil {
			t.Fatalf("accepted invalid server origin %q", invalid)
		}
	}
}

func TestPrivateIPTLSUsesDefaultCertificateAndExactHost(t *testing.T) {
	config, err := Caddyfile(&Web{Profile: "private", PublicOrigin: "https://127.0.0.1", TrustedProxy: "caddy"})
	if err != nil || !strings.Contains(config, "\tdefault_sni 127.0.0.1\n") || strings.Contains(config, "strict_sni_host") ||
		!strings.Contains(config, "https://127.0.0.1 {") || !strings.Contains(config, "https:// {\n\trespond 421\n}") {
		t.Fatalf("unexpected private IP profile: %v\n%s", err, config)
	}
}

// The signed route names the client address for the engine's per-address budget (B-02); the
// other routes never forward one, and a client cannot send its own (Caddy replaces it).
func TestSignedRouteForwardsTheClientAddress(t *testing.T) {
	config, err := Caddyfile(&Web{Profile: "server", PublicOrigin: "https://demo.example.test", TrustedProxy: "caddy",
		SignedIngress: true, RemoteMCP: true})
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(config, "handle "+SignedPath+" {")
	if start < 0 {
		t.Fatalf("no signed route:\n%s", config)
	}
	route := config[start:]
	route = route[:strings.Index(route, "\n\t}\n")]
	if !strings.Contains(route, "header_up X-Brique-Client-Address {remote_host}") {
		t.Fatalf("the signed route does not forward the client address:\n%s", route)
	}
	mcp := config[strings.Index(config, "handle /mcp {"):]
	mcp = mcp[:strings.Index(mcp, "\n\t}\n")]
	if !strings.Contains(mcp, "header_up -X-Brique-Client-Address") {
		t.Fatalf("the MCP route must not forward a client address:\n%s", mcp)
	}
}

// A stopped or starting instance does not answer the proxy: the visitor gets a 503 that says so, with Retry-After,
// rather than a 502 gateway failure. Other errors keep their own status.
func TestAnUnreachableInstanceIsAnnouncedAsUnavailable(t *testing.T) {
	config, err := Caddyfile(&Web{Profile: "server", PublicOrigin: "https://demo.example.test", TrustedProxy: "caddy"})
	if err != nil {
		t.Fatal(err)
	}
	unavailable := "\thandle_errors 502 {\n\t\theader Retry-After 10\n\t\trespond \"Brique instance unavailable: stopped, starting or restarting.\" 503\n\t}\n"
	other := "\thandle_errors {\n\t\trespond \"Service unavailable\" {err.status_code}\n\t}\n"
	at, otherAt := strings.Index(config, unavailable), strings.Index(config, other)
	if at < 0 || otherAt < at {
		t.Fatalf("no 503 for an unreachable instance before the other errors:\n%s", config)
	}
}

// A malformed signing key fingerprint is named as such, not as a format problem.
func TestAMalformedFingerprintIsNamed(t *testing.T) {
	manifest := Manifest{Format: Format, Version: Version, Alias: "demo", ExpectedPublicKeyFingerprint: "bk1_" + strings.Repeat("A", 42) + "B"}
	if err := manifest.Validate(); err == nil || !strings.Contains(err.Error(), "expected_public_key_fingerprint must be") {
		t.Fatalf("validation = %v", err)
	}
}
