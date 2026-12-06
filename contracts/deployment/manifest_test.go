/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deployment

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func sampleBundle() (Manifest, WrapperManifest) {
	digest := Digest([]byte("example"))
	return Manifest{
			Format: Format, Version: Version, Alias: "sample",
			ExpectedPublicKeyFingerprint: "bk1_" + strings.Repeat("A", 43),
			Runtime:                      Runtime{Commit: strings.Repeat("a", 40), ImageDigest: digest, Platform: "linux/arm64"},
			Paths: Paths{Instance: "/srv/brique/sample/instance", Security: "/srv/brique/sample/machine",
				Publication: "/srv/brique/sample/publication"},
			Web:         &Web{Profile: "server", PublicOrigin: "https://brique.example:8443", TrustedProxy: "caddy"},
			Git:         &Git{Remote: "origin", Branch: "instance/sample", Policy: "admin-only-fast-forward"},
			Publication: &Publication{Strategy: "prebuilt", Generation: "spub1_" + strings.Repeat("A", 43)},
		}, WrapperManifest{
			Format: WrapperFormat, Version: Version, Platform: "linux/arm64",
			Files: []File{
				{Path: "envs/env1/bin/python3", Digest: digest, Size: 2048},
				{Path: "llm/main.py", Digest: digest, Size: 42},
			},
			Wrappers: []Wrapper{{
				Context: "/root/llm", Name: "llm_core_python", Mode: "interpreted",
				Command:          []string{WrapperImageRoot + "/envs/env1/bin/python3", WrapperImageRoot + "/llm/main.py"},
				DefinitionDigest: digest, Environment: "env1",
				Bindings:     []Binding{{Context: "/root/llm", Capacity: "infer.demo"}},
				Dependencies: []Dependency{{Kind: "language", Name: "websockets", Version: "15.0.1"}},
				Secrets:      []SecretNeed{{Name: "provider_key", Env: "PROVIDER_API_KEY", Optional: true}},
			}},
		}
}

func bundleBytes(t *testing.T, m Manifest, w WrapperManifest) ([]byte, []byte) {
	t.Helper()
	wrappers, err := json.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	m.Runtime.WrapperManifestDigest = Digest(wrappers)
	manifest, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return manifest, wrappers
}

func TestReadBundle(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			manifest, wrappers := sampleBundle()
			manifest.Runtime.Platform, wrappers.Platform = platform, platform
			m, w := bundleBytes(t, manifest, wrappers)
			got, gotWrappers, err := ReadBundle(bytes.NewReader(m), bytes.NewReader(w))
			if err != nil || got.Alias != manifest.Alias || got.Runtime.Platform != platform || len(gotWrappers.Wrappers) != 1 {
				t.Fatalf("unexpected bundle: %+v %+v %v", got, gotWrappers, err)
			}
			// A semantically equivalent inventory with different bytes is a
			// different artifact and must be bound by the deployment manifest.
			w = append(w, '\n')
			if _, _, err := ReadBundle(bytes.NewReader(m), bytes.NewReader(w)); err == nil || !strings.Contains(err.Error(), "digest") {
				t.Fatalf("wanted digest error, got %v", err)
			}
		})
	}
}

func TestReadBundleRefusesInvalidDeployment(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Manifest, *WrapperManifest)
		want string
	}{
		{"identity", func(m *Manifest, _ *WrapperManifest) { m.ExpectedPublicKeyFingerprint = "bk1_bad" }, "identity"},
		{"noncanonical fingerprint", func(m *Manifest, _ *WrapperManifest) {
			m.ExpectedPublicKeyFingerprint = "bk1_" + strings.Repeat("A", 42) + "B"
		}, "identity"},
		{"image tag", func(m *Manifest, _ *WrapperManifest) { m.Runtime.ImageDigest = "sample:latest" }, "runtime"},
		{"host platform", func(m *Manifest, _ *WrapperManifest) { m.Runtime.Platform = "darwin/arm64" }, "runtime"},
		{"other Linux platform", func(_ *Manifest, w *WrapperManifest) { w.Platform = "linux/amd64" }, "platform"},
		{"unclean mount", func(m *Manifest, _ *WrapperManifest) { m.Paths.Instance += "/../instance" }, "canonical"},
		{"root mount", func(m *Manifest, _ *WrapperManifest) { m.Paths.Instance = "/" }, "canonical"},
		{"same mount", func(m *Manifest, _ *WrapperManifest) { m.Paths.Security = m.Paths.Instance }, "overlap"},
		{"nested mount", func(m *Manifest, _ *WrapperManifest) { m.Paths.Security = m.Paths.Instance + "/machine" }, "overlap"},
		{"missing publication", func(m *Manifest, _ *WrapperManifest) { m.Publication = nil }, "publication"},
		{"public local", func(m *Manifest, _ *WrapperManifest) { m.Web.Profile = "local" }, "loopback"},
		{"origin with path", func(m *Manifest, _ *WrapperManifest) { m.Web.PublicOrigin += "/ui" }, "HTTPS origin"},
		{"invalid Git branch", func(m *Manifest, _ *WrapperManifest) { m.Git.Branch = "instance/branch.lock" }, "Git"},
		{"unknown wrapper", func(_ *Manifest, w *WrapperManifest) { w.Wrappers[0].Command[0] = "/tmp/wrapper" }, "image executable"},
		{"missing executable", func(_ *Manifest, w *WrapperManifest) { w.Files = w.Files[1:] }, "image executable"},
		{"mutable script", func(_ *Manifest, w *WrapperManifest) { w.Wrappers[0].Command[1] = "/srv/brique/instance/main.py" }, "image script"},
		{"inline script", func(_ *Manifest, w *WrapperManifest) {
			w.Wrappers[0].Command = append(w.Wrappers[0].Command[:1], "-c", "print('x')")
		}, "image script"},
		{"outside image", func(_ *Manifest, w *WrapperManifest) { w.Files[0].Path = "../bin/python3" }, "file inventory"},
		{"nested file", func(_ *Manifest, w *WrapperManifest) {
			w.Files[1].Path = w.Files[0].Path + "/other"
		}, "overlapping"},
		{"duplicate wrapper", func(_ *Manifest, w *WrapperManifest) { w.Wrappers = append(w.Wrappers, w.Wrappers[0]) }, "duplicate situated"},
		{"wrong context", func(_ *Manifest, w *WrapperManifest) { w.Wrappers[0].Bindings[0].Context = "/other" }, "binding"},
		{"reserved secret", func(_ *Manifest, w *WrapperManifest) { w.Wrappers[0].Secrets[0].Env = "BRIQUE_INTERNAL" }, "secret"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			manifest, wrappers := sampleBundle()
			test.edit(&manifest, &wrappers)
			m, w := bundleBytes(t, manifest, wrappers)
			if _, _, err := ReadBundle(bytes.NewReader(m), bytes.NewReader(w)); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("wanted %s, got %v", test.want, err)
			}
		})
	}
}

func TestReadBundleRefusesAmbiguousJSON(t *testing.T) {
	manifest, wrappers := sampleBundle()
	m, w := bundleBytes(t, manifest, wrappers)
	tests := map[string][]byte{
		"unknown":          bytes.Replace(m, []byte("{"), []byte("{\"other\":true,"), 1),
		"case variant":     bytes.Replace(m, []byte("\"format\""), []byte("\"Format\""), 1),
		"duplicate":        bytes.Replace(m, []byte("\"commit\":"), []byte("\"commit\":\"other\",\"commit\":"), 1),
		"trailing":         append(bytes.Clone(m), []byte("{}")...),
		"null":             bytes.Replace(m, []byte("\"version\":\"1\""), []byte("\"version\":null"), 1),
		"invalid encoding": append(bytes.Clone(m), 0xff),
		"oversized":        append(bytes.Clone(m), bytes.Repeat([]byte(" "), ManifestLimit)...),
		"deep nesting":     []byte(strings.Repeat("[", 17) + strings.Repeat("]", 17)),
	}
	for name, input := range tests {
		t.Run(name, func(t *testing.T) {
			if _, _, err := ReadBundle(bytes.NewReader(input), bytes.NewReader(w)); err == nil {
				t.Fatal("wanted a JSON refusal")
			}
		})
	}
}
