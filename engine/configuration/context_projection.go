/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package configuration

import "fmt"

// ContextProjectionEnabled reads the architectural participation of a Context
// in the semantic projection, independently of its runtime lifecycle.
func ContextProjectionEnabled(brique map[string]any) (bool, error) {
	raw, present := brique["projection"]
	if !present {
		return true, nil
	}
	projection, ok := raw.(map[string]any)
	if !ok {
		return false, fmt.Errorf("brique.projection must be an object")
	}
	raw, present = projection["enable"]
	if !present {
		return true, nil
	}
	enabled, ok := raw.(bool)
	if !ok {
		return false, fmt.Errorf("brique.projection.enable must be a boolean")
	}
	return enabled, nil
}
