/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"brique_engine/engine/security/policysrc"
	"brique_engine/engine/security/secadmin"
	"brique_engine/launcher"
)

var deploymentMaintenance = launcher.DeploymentMaintenance{
	ReadCheckpoint: secadmin.ReadDeploymentCheckpoint,
	VerifyIdentity: func(machine, expected string) error {
		return (&secadmin.Dir{Root: machine}).VerifyDeploymentKey(expected)
	},
}

func validateDeploymentPolicySource(raw []byte) error {
	source, err := policysrc.Decode(raw)
	if err != nil {
		return err
	}
	return policysrc.Validate(source)
}
