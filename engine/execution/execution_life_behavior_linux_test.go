//go:build linux

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// lifeLinkEngineRole makes the test binary act as an engine that starts one wrapper and waits to be killed.
const lifeLinkEngineRole = "BRIQUE_TEST_LIFE_LINK_ENGINE"

func TestMain(m *testing.M) {
	if os.Getenv(lifeLinkEngineRole) == "1" {
		child := exec.Command("sleep", "60")
		setWrapperProcGroup(child)
		setWrapperLifeLink(child)
		if err := child.Start(); err != nil {
			fmt.Println("error", err)
			os.Exit(1)
		}
		fmt.Println(child.Process.Pid)
		select {} // killed by the test
	}
	os.Exit(m.Run())
}

// A wrapper started by an engine dies with it, even when the engine is killed and cannot stop it: the kernel ends it.
func TestAWrapperIsKilledWhenItsEngineIsKilledOnLinux(t *testing.T) {
	engine := exec.Command(os.Args[0], "-test.run", "^$")
	engine.Env = append(os.Environ(), lifeLinkEngineRole+"=1")
	output, err := engine.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(output).ReadString('\n')
	if err != nil {
		_ = engine.Process.Kill()
		t.Fatalf("the engine did not start its wrapper: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		_ = engine.Process.Kill()
		t.Fatalf("the engine said %q", line)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if !processAlive(pid) {
		t.Fatal("the wrapper is not running before its engine is killed")
	}

	_ = engine.Process.Kill()
	_ = engine.Wait()
	deadline := time.Now().Add(3 * time.Second)
	for processAlive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("the wrapper %d outlived its killed engine", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// processAlive says whether pid names a process that is not a zombie: a killed child whose parent died is reaped by
// init, and one not yet reaped is already dead.
func processAlive(pid int) bool {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	fields := strings.Fields(string(data[bytes.LastIndexByte(data, ')')+1:]))
	return len(fields) > 0 && fields[0] != "Z"
}
