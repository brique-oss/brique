/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/localruntime"
	"brique_engine/engine/security/activation"
	"brique_engine/engine/security/secadmin"
	"brique_engine/platform/locking"
)

type deployedSecurity struct {
	mode, root, machine, discovery, keyID string
}

func loadDeployedSecurity(mode string) (*deployedSecurity, error) {
	if runtime.GOOS != "linux" {
		return nil, errors.New("deployment administration requires the installed Linux image")
	}
	config := &deployedSecurity{mode: mode, root: deployment.ContainerRoot, machine: deployment.ContainerMachine,
		discovery: deployment.ContainerDiscovery}
	image := os.Getenv("BRIQUE_IMAGE")
	switch mode {
	case "provision":
		if _, err := deployment.ImageReferenceDigest(image); err != nil {
			return nil, err
		}
		if _, err := os.Lstat(deployment.ContainerManifest); !errors.Is(err, os.ErrNotExist) {
			return nil, errors.New("provisioning requires an unprovisioned deployment")
		}
		return config, nil
	case "online", "offline":
	default:
		return nil, errors.New("expected online, offline or provision deployment administration")
	}
	info, err := os.Lstat(deployment.ContainerManifest)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("deployment manifest is unavailable")
	}
	file, err := os.Open(deployment.ContainerManifest)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("deployment manifest changed while opening")
	}
	manifest, err := deployment.ReadManifest(file)
	if err != nil {
		return nil, err
	}
	if err := manifest.ValidateContainerSelection(runtime.GOOS+"/"+runtime.GOARCH, image, os.Getenv("BRIQUE_DEPLOY_DIR")); err != nil {
		return nil, err
	}
	config.keyID = manifest.ExpectedPublicKeyFingerprint
	return config, nil
}

func (config *deployedSecurity) engine() (*localruntime.EngineRuntimeDescriptor, error) {
	if config.mode != "online" {
		return nil, nil
	}
	object, err := locking.DirectoryObjectIdentity(config.root)
	if err != nil {
		return nil, err
	}
	key, err := localruntime.DiscoveryKey(object)
	if err != nil {
		return nil, err
	}
	descriptor, err := localruntime.LoadDescriptor(config.discovery, key)
	if err != nil || descriptor.State != localruntime.StateReady {
		// Differentiate a stopped engine from unreadable discovery or startup.
		lock, lockErr := locking.AcquireDirectoryLock(config.machine)
		if lockErr != nil {
			return nil, errors.New("machine is in use but engine security control is not ready")
		}
		return nil, lock.Close()
	}
	if descriptor.RootObject != object || descriptor.RootPath != config.root {
		return nil, errors.New("engine discovery refers to another instance")
	}
	return &descriptor, nil
}

func (config *deployedSecurity) engineSecurity(operation string) (*localruntime.SecurityStatus, error) {
	descriptor, err := config.engine()
	if err != nil || descriptor == nil {
		return nil, err
	}
	result, err := localruntime.CallControl(*descriptor, localruntime.ControlRequest{Format: localruntime.LocalControlProtocol,
		Generation: descriptor.Generation, Operation: operation})
	if err != nil {
		return nil, err
	}
	if !result.OK || result.Security == nil {
		return nil, fmt.Errorf("engine refused security operation (%s): see the runtime log", result.ErrorCode)
	}
	if result.Security.KeyID != config.keyID {
		return nil, errors.New("running engine identity differs from the deployment fingerprint")
	}
	return result.Security, nil
}

func (config *deployedSecurity) apply(result *secadmin.ApplyResult, stdout io.Writer) error {
	request := activation.Request{Generation: result.Generation, PolicyHash: result.Hash}
	if err := activation.WriteRequest(config.machine, request); err != nil {
		return fmt.Errorf("generation %s installed but activation request could not be saved: %w", result.Generation, err)
	}
	active, err := config.engineSecurity(localruntime.OperationSecurityActivate)
	if err != nil {
		return fmt.Errorf("generation %s requested: %w", result.Generation, err)
	}
	if active == nil {
		fmt.Fprintf(stdout, "Generation %s requested for the next start.\n", result.Generation)
		return nil
	}
	if active.Generation != request.Generation || active.PolicyHash != request.PolicyHash {
		return fmt.Errorf("engine did not activate requested generation %s", request.Generation)
	}
	fmt.Fprintf(stdout, "Generation %s active (%s).\n", active.Generation, active.PolicyHash)
	return nil
}

func (config *deployedSecurity) status(dir *secadmin.Dir, stdout io.Writer) error {
	generations, err := dir.Generations()
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "Signing key: %s\n", config.keyID)
	if len(generations) != 0 {
		fmt.Fprintf(stdout, "Installed generation: %s\n", generations[len(generations)-1].Name)
	} else {
		fmt.Fprintln(stdout, "Installed generation: none")
	}
	request, found, err := activation.ReadRequest(config.machine, nil)
	if err != nil {
		return err
	}
	if found {
		fmt.Fprintf(stdout, "Requested generation: %s\n", request.Generation)
	}
	active, err := config.engineSecurity(localruntime.OperationSecurityStatus)
	if err != nil {
		return err
	}
	if active != nil {
		fmt.Fprintf(stdout, "Active generation: %s (%s)\n", active.Generation, active.PolicyHash)
		return nil
	}
	store, err := activation.NewStore(config.machine, "", nil)
	if err != nil {
		return err
	}
	previous, found, err := store.Load()
	if err != nil {
		return err
	}
	if found {
		fmt.Fprintf(stdout, "Last active generation: %s (%s)\n", previous.ActiveGeneration, previous.ActivePolicyHash)
	}
	return nil
}
