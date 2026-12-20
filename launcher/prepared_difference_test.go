/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"strings"
	"testing"

	"brique_engine/contracts/deployment"
)

func preparedWithManifest(change func(*deployment.Manifest)) Instance {
	profile := PreparedProfile{Manifest: deployment.Manifest{
		Format: deployment.Format, Version: deployment.Version, Alias: "prepared",
		ExpectedPublicKeyFingerprint: "bk1_" + strings.Repeat("a", 43),
		Runtime:                      deployment.Runtime{ImageDigest: deployment.Digest([]byte("image"))},
	}}
	change(&profile.Manifest)
	return Instance{Alias: "prepared", Prepared: &profile}
}

func TestAWrongFingerprintInDeploymentJSONIsNamedWithBothKeys(t *testing.T) {
	registered := preparedWithManifest(func(*deployment.Manifest) {})
	wrong := "bk1_" + strings.Repeat("b", 43)
	err := preparedDifference(registered, preparedWithManifest(func(manifest *deployment.Manifest) {
		manifest.ExpectedPublicKeyFingerprint = wrong
	}))
	if err == nil || !strings.Contains(err.Error(), "expects signing key "+wrong) ||
		!strings.Contains(err.Error(), registered.Prepared.Manifest.ExpectedPublicKeyFingerprint) ||
		!strings.Contains(err.Error(), "machine/keys/message-signer.pem") {
		t.Fatalf("refusal = %v", err)
	}
}

func TestAChangedDeploymentJSONNamesTheChangedFields(t *testing.T) {
	registered := preparedWithManifest(func(*deployment.Manifest) {})
	err := preparedDifference(registered, preparedWithManifest(func(manifest *deployment.Manifest) {
		manifest.Runtime.ImageDigest = deployment.Digest([]byte("another image"))
	}))
	if err == nil || !strings.HasSuffix(err.Error(), "deployment.json changed runtime") {
		t.Fatalf("refusal = %v", err)
	}
}
