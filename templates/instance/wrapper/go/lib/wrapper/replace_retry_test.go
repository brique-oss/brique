/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package wrapper

import (
	"errors"
	"testing"
	"time"
)

var errHeldOpen = errors.New("held open by another process")

// On Windows a file another process reads cannot be replaced until it is closed: the replacement is retried, as in the
// engine and every runtime, and an other error is reported at once.
func TestReplaceIsRetriedWhileTheFileIsHeldOpen(t *testing.T) {
	held := func(err error) bool { return errors.Is(err, errHeldOpen) }
	attempts, slept := 0, time.Duration(0)
	err := replaceRetrying(func() error {
		attempts++
		if attempts < 3 {
			return errHeldOpen
		}
		return nil
	}, held, func(d time.Duration) { slept += d })
	if err != nil || attempts != 3 || slept != 15*time.Millisecond {
		t.Fatalf("got %v after %d attempts and %v", err, attempts, slept)
	}
	attempts = 0
	err = replaceRetrying(func() error { attempts++; return errHeldOpen }, held, func(time.Duration) {})
	if !errors.Is(err, errHeldOpen) || attempts != len(replaceDelays)+1 {
		t.Fatalf("a file never released: %v after %d attempts", err, attempts)
	}
	other := errors.New("no such file")
	attempts = 0
	if err := replaceRetrying(func() error { attempts++; return other }, held, func(time.Duration) {}); err != other || attempts != 1 {
		t.Fatalf("another error: %v after %d attempts", err, attempts)
	}
	if heldOpen(errors.New("x")) {
		t.Fatal("only a Windows sharing error is a held file")
	}
}
