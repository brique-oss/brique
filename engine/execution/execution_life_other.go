//go:build !linux

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import "os/exec"

// setWrapperLifeLink has no kernel support outside Linux: a wrapper exits when the engine's connection closes.
func setWrapperLifeLink(*exec.Cmd) {}
