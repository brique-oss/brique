/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package filesystem

import "time"

// replaceRetryDelays are the waits between attempts to replace a file that another process holds open. On Windows a
// file being read (by the engine, an editor, an antivirus or the search indexer) cannot be replaced until it is
// closed, which takes milliseconds: the replacement is retried for about two seconds before it is reported.
var replaceRetryDelays = []time.Duration{
	5 * time.Millisecond, 10 * time.Millisecond, 20 * time.Millisecond, 50 * time.Millisecond,
	100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 600 * time.Millisecond, 800 * time.Millisecond,
}

// retryWhileHeld runs move again while it fails because the file is held open (held), up to the retry delays.
func retryWhileHeld(move func() error, held func(error) bool, sleep func(time.Duration)) error {
	err := move()
	for _, delay := range replaceRetryDelays {
		if err == nil || !held(err) {
			return err
		}
		sleep(delay)
		err = move()
	}
	return err
}
