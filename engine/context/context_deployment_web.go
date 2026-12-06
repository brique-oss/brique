/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package context

import (
	"maps"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/configuration"
)

func deploymentMatterConfig(current map[string]any, origin string) map[string]any {
	config := make(map[string]any, len(current)+2)
	maps.Copy(config, current)
	config[configuration.KeyMatterLeaseListen] = deployment.MatterLoopback
	config[configuration.KeyMatterPublicURL] = origin
	return config
}
