/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

type fakeWebHostProcess struct {
	interruptible  bool
	signals, kills int
}

func (process *fakeWebHostProcess) Signal(os.Signal) error {
	process.signals++
	if !process.interruptible {
		return errors.New("not supported by windows")
	}
	return nil
}

func (process *fakeWebHostProcess) Kill() error { process.kills++; return nil }

func TestWebHostStopWithoutInterruptEndsTheLifetimeInsteadOfKilling(t *testing.T) {
	child, keepalive, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	process := &fakeWebHostProcess{}
	requestWebHostStop(process, &supervisorLifetime{child: child, keepalive: keepalive})
	if process.kills != 0 {
		t.Fatal("a web host that can be asked to stop must not be killed")
	}
	// brique-web sees the end of its lifetime pipe: its stop request.
	read := make(chan error, 1)
	go func() { _, err := child.Read(make([]byte, 1)); read <- err }()
	select {
	case err := <-read:
		if !errors.Is(err, io.EOF) {
			t.Fatalf("the web host must read the end of its lifetime, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the lifetime pipe was not closed")
	}
}

func TestWebHostStopPrefersTheInterruptAndKillsOnlyAsALastResort(t *testing.T) {
	interruptible := &fakeWebHostProcess{interruptible: true}
	requestWebHostStop(interruptible, nil)
	if interruptible.signals != 1 || interruptible.kills != 0 {
		t.Fatalf("got %+v", interruptible)
	}
	stuck := &fakeWebHostProcess{}
	requestWebHostStop(stuck, nil)
	if stuck.kills != 1 {
		t.Fatal("with neither interrupt nor lifetime, the web host is killed")
	}
}
