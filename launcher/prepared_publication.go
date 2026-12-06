/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

func (supervisor *Supervisor) PublishPrepared(ctx context.Context, alias, generation string) (Instance, error) {
	commandLock := supervisor.commandLock(alias)
	commandLock.Lock()
	defer commandLock.Unlock()

	previous, err := supervisor.store.Get(alias)
	if err != nil {
		return Instance{}, err
	}
	if previous.Prepared == nil || previous.Prepared.PublicationStore == "" || !publicationIDPattern.MatchString(generation) {
		return Instance{}, errors.New("publication requires a prepared generation in the mounted publication store")
	}
	next := previous
	next.PublicationID = generation
	next.PublicationPath = filepath.Join(previous.Prepared.PublicationStore, generation)
	if err := supervisor.verifyPublication(next); err != nil {
		return Instance{}, err
	}
	if generation == previous.PublicationID {
		return previous, nil
	}
	if !previous.Autostart {
		status, err := supervisor.Status(ctx, alias)
		if err != nil || status.PID != 0 {
			return Instance{}, errors.New("publication requires the stopped engine to finish shutting down")
		}
		return next, supervisor.store.savePreparedPublication(previous, next)
	}
	if _, err := supervisor.stopLocked(ctx, alias, false); err != nil {
		return Instance{}, err
	}
	// Keep the previous selection durable until the candidate is ready.
	// A supervisor crash during the switch boots the previous generation.
	_, switchErr := supervisor.startLocked(ctx, next)
	if switchErr == nil {
		switchErr = supervisor.store.savePreparedPublication(previous, next)
	}
	if switchErr == nil {
		return next, nil
	}
	recovery, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	if _, err := supervisor.stopLocked(recovery, alias, false); err != nil {
		return Instance{}, errors.Join(switchErr, fmt.Errorf("stop failed publication: %w", err))
	}
	if _, err := supervisor.startLocked(recovery, previous); err != nil {
		return Instance{}, errors.Join(switchErr, fmt.Errorf("restore previous publication: %w", err))
	}
	return Instance{}, fmt.Errorf("publication refused and previous generation restored: %w", switchErr)
}
