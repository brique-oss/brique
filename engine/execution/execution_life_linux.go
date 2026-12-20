//go:build linux

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"os/exec"
	"syscall"
)

// setWrapperLifeLink ties a wrapper or a build to the engine: the kernel kills it when the engine dies, even killed
// (engine/README.md, "Stopping"). Elsewhere the wrapper libraries exit when the engine's connection closes.
func setWrapperLifeLink(cmd *exec.Cmd) {
	wrapperProcAttr(cmd).Pdeathsig = syscall.SIGKILL
}
