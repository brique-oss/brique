/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package matter

import "brique_engine/engine/junction"

// Entries that only the tests use (review X7-16). They are thin forms of the production entries,
// kept out of the engine binary; the tests of the external package see them too.

func NewMatterLoop(frame *junction.ContextRegistry) *MatterLoop {
	return NewMatterLoopWithConfig(frame, nil)
}

// NewMatterLoopWithConfig constructs Matter with optional data-plane limits.
// Non-positive or malformed values retain the defaults.
func NewMatterLoopWithConfig(frame *junction.ContextRegistry, cfg map[string]any) *MatterLoop {
	return NewMatterLoopWithSharedHTTP(frame, cfg, nil)
}

// NewMatterLoopWithSharedHTTP joins an instance-wide Matter data plane. The
// root Context passes nil and creates it; descendants receive that same getter.
func NewMatterLoopWithSharedHTTP(frame *junction.ContextRegistry, cfg map[string]any, sharedHTTP *HTTPSubstanceGetter) *MatterLoop {
	return NewMatterLoopWithSharedServices(frame, cfg, sharedHTTP, nil)
}
