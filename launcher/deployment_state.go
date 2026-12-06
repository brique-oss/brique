/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"brique_engine/contracts/deployment"
)

const (
	deploymentStateRead  = "brique.deployment-state.read/1"
	deploymentStateWrite = "brique.deployment-state.write/1"
)

func ReadDeploymentRuntime(file string, expected deployment.Runtime) (RuntimeManifest, error) {
	manifest, err := loadRuntimeManifest(file)
	if err != nil {
		return RuntimeManifest{}, err
	}
	if err := validateRuntimeManifest(manifest); err != nil {
		return RuntimeManifest{}, err
	}
	if manifest.Platform.OS+"/"+manifest.Platform.Arch != expected.Platform ||
		manifest.Provenance.VCSRevision != expected.Commit || manifest.EngineBuild.VCSRevision != expected.Commit {
		return RuntimeManifest{}, errors.New("runtime package commit or platform differs from the deployment")
	}
	if err := requireColdStateContract(manifest); err != nil {
		return RuntimeManifest{}, err
	}
	return manifest, nil
}

func requireColdStateContract(manifest RuntimeManifest) error {
	if !slices.Contains(manifest.Contracts, deploymentStateRead) || !slices.Contains(manifest.Contracts, deploymentStateWrite) {
		return errors.New("runtime does not declare support for deployment state format 1")
	}
	for _, contract := range manifest.Contracts {
		if strings.HasPrefix(contract, "brique.deployment-state.write/") && contract != deploymentStateWrite {
			return fmt.Errorf("runtime writes unsupported durable format %q: a qualified migration is required", contract)
		}
	}
	return nil
}
