// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package secadmin

import (
	"testing"

	"brique_engine/engine/junction"
	"brique_engine/engine/security/activation"
	"brique_engine/engine/security/manager"
)

func TestMessageKeyRotationPreservesTheInstalledPolicy(t *testing.T) {
	d, _ := initLocal(t)
	manager := startLocalEngine(t, d)
	oldID := manager.Runtime().Signers().Active().Descriptor().KeyID
	if err := d.PrincipalAdd("draft", "user", newMachineKey(t).public); err != nil {
		t.Fatal(err)
	}
	prepared, err := d.PrepareMessageKey()
	if err != nil || prepared.ID == oldID || prepared.PublicKey == "" {
		t.Fatalf("prepared key: %+v, %v", prepared, err)
	}
	if existing, err := d.PrepareMessageKey(); err != nil || existing != prepared {
		t.Fatalf("repeated preparation changed the promised public key: %+v, %v", existing, err)
	}
	if err := d.DiscardPreparedMessageKey(oldID); err == nil {
		t.Fatal("discarded a key other than the prepared one")
	}
	if err := d.DiscardPreparedMessageKey(prepared.ID); err != nil {
		t.Fatal(err)
	}
	replacement, err := d.PrepareMessageKey()
	if err != nil || replacement.ID == prepared.ID {
		t.Fatalf("discarded key was reused: %+v, %v", replacement, err)
	}
	prepared = replacement
	if _, err := d.ChangeMessageKey(oldID, true, false); err == nil {
		t.Fatal("revoked the current signing key")
	}
	if _, err := d.ChangeMessageKey(oldID, false, false); err == nil {
		t.Fatal("activated a key other than the prepared one")
	}
	result, err := d.ChangeMessageKey(prepared.ID, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if identity, err := d.Identity(); err != nil || identity.MessageKeyID != oldID {
		t.Fatalf("reported the replacement as active before reload: %+v, %v", identity, err)
	}
	if _, err := d.ChangeMessageKey(oldID, true, false); err == nil {
		t.Fatal("revoked the old key before the replacement was active")
	}
	if err := manager.Reload(offlineCatalog()); err != nil {
		t.Fatal(err)
	}
	if identity, err := d.Identity(); err != nil || identity.MessageKeyID != prepared.ID {
		t.Fatalf("identity did not switch: %+v, %v", identity, err)
	}
	status, err := d.MessageKeys(true)
	if err != nil || status.Prepared != nil || status.ActiveGeneration != result.Generation || len(status.Retained) != 1 || status.Retained[0].ID != oldID {
		t.Fatalf("retained signer or activation missing: %+v, %v", status, err)
	}
	if len(manager.Runtime().Signers().Descriptors()) != 2 {
		t.Fatal("the engine did not keep the previous key for decryption during rotation")
	}
	if _, err := d.ChangeMessageKey(oldID, true, false); err != nil {
		t.Fatal(err)
	}
	if err := manager.Reload(offlineCatalog()); err != nil {
		t.Fatal(err)
	}
	if keys := manager.Runtime().Signers().Descriptors(); len(keys) != 1 || keys[0].KeyID != prepared.ID {
		t.Fatalf("old key survived revocation in the new runtime: %+v", keys)
	}
	if d, err := d.Diff(); err != nil || len(d.Changes) == 0 || d.Changes[0].Principal != "draft" {
		t.Fatalf("rotation changed the pending policy edit: %+v, %v", d, err)
	}
}

func TestRevokePrincipalKeyKeepsTheReplacementUsable(t *testing.T) {
	d, _ := initLocal(t)
	previous, replacement := newMachineKey(t), newMachineKey(t)
	if err := d.PrincipalAdd("remote", "instance", previous.public); err != nil {
		t.Fatal(err)
	}
	if err := d.PrincipalKeyAdd("remote", replacement.public, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Apply(ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	manager := startLocalEngine(t, d)
	if err := d.PrincipalKeyRevoke("remote", previous.id); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Runtime().Trust().Active().Authenticate(previous.id, d.now()); err != nil {
		t.Fatalf("unapplied changes affected the active key: %v", err)
	}
	if _, err := d.Apply(ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := manager.Reload(offlineCatalog()); err != nil {
		t.Fatal(err)
	}
	active := manager.Runtime().Trust().Active()
	if _, err := active.Authenticate(previous.id, d.now()); err == nil {
		t.Fatal("the revoked key authenticated")
	}
	if _, err := active.Authenticate(replacement.id, d.now()); err != nil {
		t.Fatalf("the replacement key became unusable: %v", err)
	}
}

func TestMessageKeyPreparationRefusesCarriedGenerations(t *testing.T) {
	d, _ := initSplit(t)
	if status, err := d.MessageKeys(true); err != nil || status.Managed {
		t.Fatalf("unmanaged key status: %+v, %v", status, err)
	}
	if _, err := d.PrepareMessageKey(); err == nil {
		t.Fatal("prepared a replacement for a carried identity")
	}
}

// A deployment pins its signing key; after a rotation the pin is the activated key, which the maintenance checks
// must accept, and the previous key no longer matches (engine/README.md, "Rotating the signing key of a deployed
// instance").
func TestTheDeploymentPinFollowsTheActivatedKey(t *testing.T) {
	d, _ := initLocal(t)
	status, err := d.MessageKeys(true)
	if err != nil {
		t.Fatal(err)
	}
	oldID := status.InstalledKey.ID
	if err := d.VerifyDeploymentKey(oldID); err != nil {
		t.Fatalf("the original key is not the pin before rotation: %v", err)
	}
	prepared, err := d.PrepareMessageKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.VerifyDeploymentKey(oldID); err != nil {
		t.Fatalf("preparing a key changed the active one: %v", err)
	}
	if _, err := d.ChangeMessageKey(prepared.ID, false, false); err != nil {
		t.Fatal(err)
	}
	if err := d.VerifyDeploymentKey(prepared.ID); err != nil {
		t.Fatalf("the activated key is not accepted as the pin: %v", err)
	}
	if err := d.VerifyDeploymentKey(oldID); err == nil {
		t.Fatal("the previous key is still accepted as the pin")
	}
}

// A deployed engine restarted after a key rotation starts on its durable generation, still signed by the previous
// key, with the pin already naming the new one: it adopts the requested generation before readiness and checks the
// pin there, as cmd/brique does (Start, then Reload).
func TestADeployedEngineRestartsOnTheRotatedKey(t *testing.T) {
	d, instance := initLocal(t)
	status, err := d.MessageKeys(true)
	if err != nil {
		t.Fatal(err)
	}
	start := func(pin string) (*manager.Manager, error) {
		m, err := manager.Start(manager.Options{SecurityDirectory: d.Root, RequireReadOnlyKeyFiles: true, ExpectedMessageKeyID: pin},
			offlineCatalog(), junction.NewContextCommRegistry())
		if err != nil {
			return nil, err
		}
		if err := m.Reload(offlineCatalog()); err != nil {
			_ = m.Close()
			return nil, err
		}
		return m, nil
	}
	first, err := start(status.InstalledKey.ID)
	if err != nil {
		t.Fatalf("the engine refused the original key: %v", err)
	}
	_ = first.Close()
	prepared, err := d.PrepareMessageKey()
	if err != nil {
		t.Fatal(err)
	}
	applied, err := d.ChangeMessageKey(prepared.ID, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := activation.WriteRequest(d.Root, activation.Request{Generation: applied.Generation, PolicyHash: applied.Hash}); err != nil {
		t.Fatal(err)
	}
	if m, err := start(status.InstalledKey.ID); err == nil {
		_ = m.Close()
		t.Fatal("the engine adopted the rotated generation under the previous pin")
	}
	// The cold checkpoint a backup or a runtime switch takes on the stopped engine follows the same rule.
	if _, err := ReadDeploymentCheckpoint(prepared.ID, instance, d.Root); err != nil {
		t.Fatalf("the checkpoint refused the rotated key before the restart: %v", err)
	}
	if _, err := ReadDeploymentCheckpoint(status.InstalledKey.ID, instance, d.Root); err == nil {
		t.Fatal("the checkpoint accepted the previous key with the rotation requested")
	}
	m, err := start(prepared.ID)
	if err != nil {
		t.Fatalf("the engine did not restart on the rotated key: %v", err)
	}
	defer m.Close()
	if got := m.Runtime().Signers().Active().Descriptor().KeyID; got != prepared.ID {
		t.Fatalf("the engine signs with %s, want %s", got, prepared.ID)
	}
	if m, err := start(status.InstalledKey.ID); err == nil {
		_ = m.Close()
		t.Fatal("the previous key is still accepted once the rotation is adopted")
	}
}
