/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package filesystem

import (
	"errors"
	"testing"
	"time"
)

var errHeld = errors.New("held open by another process")

func TestReplaceRetriesWhileTheFileIsHeldOpen(t *testing.T) {
	attempts, slept := 0, time.Duration(0)
	err := retryWhileHeld(func() error {
		attempts++
		if attempts < 4 {
			return errHeld
		}
		return nil
	}, func(err error) bool { return errors.Is(err, errHeld) }, func(d time.Duration) { slept += d })
	if err != nil || attempts != 4 {
		t.Fatalf("a file released after a few milliseconds must be replaced: %v after %d attempts", err, attempts)
	}
	if slept <= 0 || slept > time.Second {
		t.Fatalf("waited %v", slept)
	}
}

func TestReplaceGivesUpAfterAboutTwoSecondsAndNeverRetriesOtherErrors(t *testing.T) {
	attempts, slept := 0, time.Duration(0)
	err := retryWhileHeld(func() error { attempts++; return errHeld },
		func(err error) bool { return errors.Is(err, errHeld) }, func(d time.Duration) { slept += d })
	if !errors.Is(err, errHeld) || attempts != len(replaceRetryDelays)+1 || slept < time.Second || slept > 3*time.Second {
		t.Fatalf("got %v after %d attempts and %v", err, attempts, slept)
	}
	other := errors.New("no such file")
	attempts = 0
	if err := retryWhileHeld(func() error { attempts++; return other }, func(err error) bool { return errors.Is(err, errHeld) }, func(time.Duration) {}); err != other || attempts != 1 {
		t.Fatalf("an error that is not a held file is reported at once: %v after %d", err, attempts)
	}
}
