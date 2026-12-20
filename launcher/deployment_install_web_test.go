/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A private origin (an IP address, Caddy's internal CA) is served only from a LAN, VPN or loopback address; a public
// DNS origin may listen on a public one (review F-16).
func TestAPrivateOriginListensOnlyOnAPrivateAddress(t *testing.T) {
	instance := Instance{PublicationPath: "/publications/p1"}
	proxy := "caddy@sha256:" + strings.Repeat("a", 64)
	for _, test := range []struct {
		origin, bind string
		ok           bool
	}{
		{"https://192.168.1.10", "192.168.1.10", true},
		{"https://100.64.0.7", "100.64.0.7", true},
		{"https://192.168.1.10", "203.0.113.5", false},
		{"https://brique.example.org", "203.0.113.5", true},
	} {
		request := deployRequest{WebOrigin: test.origin, BindIP: test.bind, ProxyImage: proxy}
		if err := request.validateWeb(instance); (err == nil) != test.ok {
			t.Errorf("%s on %s: %v, want ok=%v", test.origin, test.bind, err, test.ok)
		}
	}
}

// The web API deploys only the image built from the deploy/ definition: a request that names an image or build
// inputs is refused, and an image made by hand is installed from the command line (review F-18).
func TestTheDeploymentAPIRefusesAnImageOrBuildInputs(t *testing.T) {
	base := `"host": "deploy@example.org", "directory": "/srv/brique/demo", "alias": "demo", "platform": "linux/amd64"`
	for _, extra := range []string{
		`"image": "registry.example.org/demo@sha256:` + strings.Repeat("a", 64) + `"`,
		`"build": {"runtime": "/opt/runtime", "builder_image": "", "base_image": "", "tag": "registry.example.org/demo:1"}`,
	} {
		request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{"+base+", "+extra+"}"))
		var decoded deployRequest
		if err := decodeWebUIBody(request, &decoded); err == nil {
			t.Fatalf("a deployment request with %s was accepted", extra)
		}
	}
	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{"+base+"}"))
	var decoded deployRequest
	if err := decodeWebUIBody(request, &decoded); err != nil || decoded.Image != "" {
		t.Fatalf("a deployment request without an image: %v, image %q", err, decoded.Image)
	}
}
