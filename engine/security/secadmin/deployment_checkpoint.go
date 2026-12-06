/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package secadmin

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/security/activation"
	"brique_engine/engine/security/hostdir"
	"brique_engine/engine/security/replay"
	"brique_engine/platform/protectedfile"
)

// ReadDeploymentCheckpoint validates the identity, activation and replay of
// the supplied tree. The deployment operator holds the stopped-state locks.
func ReadDeploymentCheckpoint(expected, root, machine string) (deployment.ColdCheckpoint, error) {
	if err := validateColdMachineTree(machine); err != nil {
		return deployment.ColdCheckpoint{}, err
	}
	dir := &Dir{Root: machine}
	if hostdir.HasPolicy(root) {
		dir.PolicyRoot, dir.Carry = hostdir.PolicyDirectory(root), hostdir.CarriesGenerations(root)
	}
	if err := dir.VerifyDeploymentKey(expected); err != nil {
		return deployment.ColdCheckpoint{}, err
	}
	store, err := activation.NewStore(machine, "", nil)
	if err != nil {
		return deployment.ColdCheckpoint{}, err
	}
	state, found, err := store.Load()
	if err != nil || !found {
		return deployment.ColdCheckpoint{}, errors.New("activation state is missing or invalid")
	}
	generation, err := dir.LoadGeneration(state.ActiveGeneration)
	if err != nil || generation.Hash != state.ActivePolicyHash ||
		generation.Policy.InstanceID != state.InstanceID || generation.Policy.PolicyID != state.PolicyID ||
		strconv.FormatUint(generation.Revision, 10) != state.HighestRevision || generation.Policy.PreviousPolicyHash != state.PreviousPolicyHash {
		return deployment.ColdCheckpoint{}, errors.New("active signed policy does not match the durable activation")
	}
	request, requested, err := activation.ReadRequest(machine, nil)
	if err != nil {
		return deployment.ColdCheckpoint{}, err
	}
	// After a key rotation the active generation is still signed by the previous key until the next start adopts
	// the requested one: the pin then names the requested generation's signer.
	pinned := state.ActiveGeneration
	if requested && request.Generation != state.ActiveGeneration {
		pinned = request.Generation
	}
	if err := dir.VerifyActivationIdentity(pinned, state.InstanceID, expected); err != nil {
		return deployment.ColdCheckpoint{}, err
	}
	var requestDigest string
	if requested {
		pending, err := dir.LoadGeneration(request.Generation)
		if err != nil || pending.Hash != request.PolicyHash || pending.Revision < generation.Revision {
			return deployment.ColdCheckpoint{}, errors.New("requested security generation is incomplete or invalid")
		}
		raw, err := json.Marshal(request)
		if err != nil {
			return deployment.ColdCheckpoint{}, err
		}
		requestDigest = deployment.Digest(raw)
	}
	activationBytes, err := protectedfile.ReadProtectedFile(machine, activation.DefaultFile,
		protectedfile.ProtectedFileOptions{MaxBytes: activation.MaxStateBytes})
	if err != nil {
		return deployment.ColdCheckpoint{}, err
	}
	journal, err := protectedfile.OpenProtectedFile(filepath.Join(machine, "replay.journal"), false, nil, nil)
	if err != nil {
		return deployment.ColdCheckpoint{}, fmt.Errorf("replay journal unavailable: %w", err)
	}
	defer journal.Close()
	if err := replay.VerifyJournal(journal, replay.DefaultLimits()); err != nil {
		return deployment.ColdCheckpoint{}, err
	}
	if _, err := journal.Seek(0, io.SeekStart); err != nil {
		return deployment.ColdCheckpoint{}, err
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, journal); err != nil {
		return deployment.ColdCheckpoint{}, err
	}
	return deployment.ColdCheckpoint{Format: deployment.ColdCheckpointFormat, SigningKeyID: expected, ActiveGeneration: state.ActiveGeneration,
		ActivationDigest: deployment.Digest(activationBytes), ReplayDigest: "sha256:" + hex.EncodeToString(digest.Sum(nil)), RequestedDigest: requestDigest}, nil
}

func validateColdMachineTree(machine string) error {
	return filepath.WalkDir(machine, func(file string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		header, err := tar.FileInfoHeader(info, "")
		if err != nil || (!info.IsDir() && !info.Mode().IsRegular()) || info.Mode().Perm()&0o077 != 0 ||
			(os.Geteuid() >= 0 && header.Uid != os.Geteuid()) {
			relative, _ := filepath.Rel(machine, file)
			return fmt.Errorf("unsafe owner, mode or file type in machine state: %s", relative)
		}
		return nil
	})
}
