/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"brique_engine/engine/localruntime"
	"brique_engine/platform/locking"
)

func monitorEngineReadiness(ctx context.Context, discovery, root, generation string) (func() bool, error) {
	if discovery == "" && root == "" && generation == "" {
		return nil, nil
	}
	if discovery == "" || root == "" || !localruntime.ValidGeneration(generation) {
		return nil, errors.New("incomplete engine readiness configuration")
	}
	object, err := locking.DirectoryObjectIdentity(root)
	if err != nil {
		return nil, err
	}
	key, err := localruntime.DiscoveryKey(object)
	if err != nil {
		return nil, err
	}
	probe := func() bool {
		descriptor, err := localruntime.LoadDescriptor(discovery, key)
		if err != nil || descriptor.RootObject != object || descriptor.RootPath != root ||
			descriptor.Generation != generation || descriptor.State != localruntime.StateReady {
			return false
		}
		response, err := localruntime.CallControl(descriptor, localruntime.ControlRequest{Format: localruntime.LocalControlProtocol,
			Generation: generation, Operation: localruntime.OperationStatus})
		return err == nil && response.OK && response.State == localruntime.StateReady && response.PID == descriptor.PID
	}
	if !probe() {
		return nil, errors.New("engine readiness could not be verified")
	}
	var ready atomic.Bool
	ready.Store(true)
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ready.Store(probe())
			}
		}
	}()
	return ready.Load, nil
}
