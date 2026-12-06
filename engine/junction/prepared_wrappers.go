/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package junction

import (
	"errors"

	"brique_engine/contracts/deployment"
)

type PreparedWrapperProvider interface {
	PreparedWrappers() *deployment.Prepared
}

func (r *ContextCommRegistry) EnableDeploymentProxy() { r.deploymentUsesProxy.Store(true) }

func (r *ContextCommRegistry) DeploymentUsesProxy() bool { return r.deploymentUsesProxy.Load() }

func (r *ContextCommRegistry) InstallPreparedWrappers(inventory *deployment.Prepared) error {
	if inventory == nil || !r.preparedWrappers.CompareAndSwap(nil, inventory) {
		return errors.New("prepared wrapper inventory is missing or already installed")
	}
	return nil
}

func (r *ContextCommRegistry) PreparedWrappers() *deployment.Prepared {
	return r.preparedWrappers.Load()
}
