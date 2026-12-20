/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"brique_engine/contracts/deployment"
)

func TestContainerOptionsUseInstalledImageAndMounts(t *testing.T) {
	const root = "/srv/brique/demo"
	digest := deployment.Digest([]byte("image"))
	manifest := deployment.Manifest{
		Runtime: deployment.Runtime{ImageDigest: digest, Platform: "linux/arm64"},
		Paths:   deployment.Paths{Instance: root + "/instance", Security: root + "/machine"},
	}
	reference := "registry.example/brique@" + digest
	options, err := containerOptions(manifest, "linux/arm64", reference, root, "")
	if err != nil || options.RootPath != containerRoot || options.SecurityDirectory != containerMachine ||
		options.RuntimePath != containerRuntime || options.PublicationPath != "" {
		t.Fatalf("unexpected local options: %#v, %v", options, err)
	}
	for _, test := range []struct {
		name, platform, image, dir string
	}{
		{"mutable tag", "linux/arm64", "registry.example/brique:latest", root},
		{"another digest", "linux/arm64", "registry.example/brique@" + deployment.Digest([]byte("other")), root},
		{"another platform", "linux/amd64", reference, root},
		{"wrong host path", "linux/arm64", reference, root + "-wrong"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := containerOptions(manifest, test.platform, test.image, test.dir, ""); err == nil {
				t.Fatal("invalid container selection was accepted")
			}
		})
	}
	manifest.Web = &deployment.Web{Profile: "local"}
	manifest.Paths.Publication = root + "/publication"
	manifest.Publication = &deployment.Publication{Strategy: "prebuilt"}
	options, err = containerOptions(manifest, "linux/arm64", reference, root, manifest.Paths.Publication)
	if err != nil || options.PublicationPath != containerPublication {
		t.Fatalf("unexpected publication options: %#v, %v", options, err)
	}
	if _, err := containerOptions(manifest, "linux/arm64", reference, root, ""); err == nil {
		t.Fatal("deployment accepted a missing publication mount")
	}
	manifest.Web = &deployment.Web{Profile: "server", PublicOrigin: "https://demo.example.test", TrustedProxy: "caddy"}
	options, err = containerOptions(manifest, "linux/arm64", reference, root, manifest.Paths.Publication)
	if err != nil || options.Web == nil || options.Web.Address != deployment.WebLoopback ||
		len(options.Web.TrustedProxies) != 1 || options.Web.TrustedProxies[0] != "127.0.0.1" {
		t.Fatalf("unexpected TLS profile: %#v, %v", options, err)
	}
}

func TestWebReadinessProbesLocalHealth(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodHead || request.URL.Path != "/__brique/health" {
			http.NotFound(writer, request)
		}
	}))
	defer server.Close()
	if err := checkWebReadiness(context.Background(), server.URL+"/"); err != nil {
		t.Fatal(err)
	}
	if err := checkWebReadiness(context.Background(), strings.Replace(server.URL, "127.0.0.1", "localhost", 1)); err == nil {
		t.Fatal("readiness accepted a non-local-host address")
	}
	server.Close()
	if err := checkWebReadiness(context.Background(), server.URL); err == nil {
		t.Fatal("readiness accepted an unavailable server")
	}
}
