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
