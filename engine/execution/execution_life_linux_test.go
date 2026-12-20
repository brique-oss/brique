//go:build linux

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"os/exec"
	"syscall"
	"testing"
)

// The kernel kills a wrapper with its engine; its own process group, when it has one, stays.
func TestAWrapperDiesWithItsEngineOnLinux(t *testing.T) {
	cmd := exec.Command("true")
	setWrapperProcGroup(cmd)
	setWrapperLifeLink(cmd)
	if cmd.SysProcAttr.Pdeathsig != syscall.SIGKILL || !cmd.SysProcAttr.Setpgid {
		t.Fatalf("process attributes = %#v", cmd.SysProcAttr)
	}
}
