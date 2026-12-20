/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package comm

// Entries that only the tests use (review X7-16). They are thin forms of the production entries,
// kept out of the engine binary; the tests of the external package see them too.

// NewHTTPSInterfaceRuntime is the test form of newHTTPSInterfaceRuntimeIn.
func NewHTTPSInterfaceRuntime(ic InterfaceCfg) (*InterfaceRuntime, error) {
	return newHTTPSInterfaceRuntimeIn(ic, "")
}

func NewWebSocketRuntime(cfg InterfaceCfg) (*InterfaceRuntime, error) {
	return NewWebSocketRuntimeWithFrame(nil, cfg)
}
