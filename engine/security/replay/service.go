/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package replay

import (
	"context"
	"fmt"
	"sync"
	"time"
)

const MinimumRetentionAfterExpiry = 30 * time.Second

// Coordinator is the narrow durable replay contract consumed by the security
// runtime. It permits no deletion or journal replacement from Communication.
type Coordinator interface {
	Reserve(context.Context, Key, string, time.Time) (Reservation, error)
	ReserveRefusal(context.Context, Key, string, time.Time) (Reservation, error)
	ReserveWith(context.Context, Key, string, time.Time, ReserveOptions) (Reservation, error)
	MarkDispatched(Key, string) error
	RecordRunning(Key, string, []byte) error
	Complete(Key, string, []byte) error
	Reject(Key, string, []byte) error
	MarkOutcomeUnknown(Key, string) error
	Lookup(Key) (Entry, bool)
	Close() error
}

// Service combines bounded group-commit reservation with durable transitions.
// It owns both the batcher and ledger and closes them in that order.
type Service struct {
	ledger    *Ledger
	batcher   *Batcher
	retention time.Duration
	closeOnce sync.Once
	// stopMaintenance ends the background compaction, if one was started.
	stopMaintenance func()
	closeErr        error
	stopFlush       chan struct{}
	flushDone       chan struct{}
}

// UnsyncedFlushInterval bounds how long a transition record may wait for a
// synchronization when no reservation comes to carry it.
const UnsyncedFlushInterval = 250 * time.Millisecond

func NewService(ledger *Ledger, batching BatchOptions, retentionAfterExpiry time.Duration) (*Service, error) {
	if ledger == nil || retentionAfterExpiry < MinimumRetentionAfterExpiry || retentionAfterExpiry > 30*24*time.Hour {
		return nil, fmt.Errorf("invalid replay service configuration")
	}
	batcher, err := NewBatcher(ledger, batching)
	if err != nil {
		return nil, err
	}
	service := &Service{ledger: ledger, batcher: batcher, retention: retentionAfterExpiry,
		stopFlush: make(chan struct{}), flushDone: make(chan struct{})}
	go service.flushLoop()
	return service, nil
}

func (service *Service) flushLoop() {
	defer close(service.flushDone)
	ticker := time.NewTicker(UnsyncedFlushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-service.stopFlush:
			return
		case <-ticker.C:
			// A failure poisons the ledger, which every later call reports.
			_ = service.ledger.FlushUnsynced()
		}
	}
}

func (service *Service) Reserve(ctx context.Context, key Key, requestHash string, expiresAt time.Time) (Reservation, error) {
	return service.reserve(ctx, key, requestHash, expiresAt, false)
}

// ReserveRefusal caches a network refusal for HTTP retries. Its identifier
// does not become a permanent admission because the request cannot dispatch.
func (service *Service) ReserveRefusal(ctx context.Context, key Key, requestHash string, expiresAt time.Time) (Reservation, error) {
	return service.reserve(ctx, key, requestHash, expiresAt, true)
}

func (service *Service) reserve(ctx context.Context, key Key, requestHash string, expiresAt time.Time, refusalOnly bool) (Reservation, error) {
	return service.ReserveWith(ctx, key, requestHash, expiresAt, ReserveOptions{RefusalOnly: refusalOnly})
}

// ReserveOptions qualifies a reservation.
type ReserveOptions struct {
	// RefusalOnly: the request is answered with a refusal and never dispatched (ReserveRefusal).
	RefusalOnly bool
	// Lifetime > 0 means the envelope expires: its entry leaves no proof once dropped. Lifetime is
	// the longest life of such an envelope (wire.MaxLifetime).
	Lifetime time.Duration
	// RatePerSecond and Burst are the principal's announced rate (0: not limited). The principal
	// may then hold what that rate needs over the life of an entry, beyond the ledger's default
	// share: rate × (Lifetime + retention) + burst (decision B of X2-06).
	RatePerSecond int
	Burst         int
}

// ReserveWith reserves a request with its options.
func (service *Service) ReserveWith(ctx context.Context, key Key, requestHash string, expiresAt time.Time, options ReserveOptions) (Reservation, error) {
	if service == nil || service.batcher == nil {
		return Reservation{}, ErrUnavailable
	}
	quota := 0
	if options.RatePerSecond > 0 && options.Lifetime > 0 {
		quota = int(float64(options.RatePerSecond)*(options.Lifetime+service.retention).Seconds()) + options.Burst
	}
	return service.batcher.reserve(ctx, reserveRequest{
		key: key, requestHash: requestHash, expiresAt: expiresAt, retainUntil: expiresAt.Add(service.retention),
		refusalOnly: options.RefusalOnly, expiring: options.Lifetime > 0, quota: quota,
	})
}

func (service *Service) MarkDispatched(key Key, hash string) error {
	return service.ledger.MarkDispatched(key, hash)
}
func (service *Service) RecordRunning(key Key, hash string, envelope []byte) error {
	return service.ledger.RecordRunning(key, hash, envelope)
}
func (service *Service) Complete(key Key, hash string, envelope []byte) error {
	return service.ledger.Complete(key, hash, envelope)
}
func (service *Service) Reject(key Key, hash string, envelope []byte) error {
	return service.ledger.Reject(key, hash, envelope)
}
func (service *Service) MarkOutcomeUnknown(key Key, hash string) error {
	return service.ledger.MarkOutcomeUnknown(key, hash)
}
func (service *Service) Lookup(key Key) (Entry, bool) { return service.ledger.Lookup(key) }

func (service *Service) Close() error {
	if service == nil {
		return nil
	}
	service.closeOnce.Do(func() {
		if service.stopMaintenance != nil {
			service.stopMaintenance()
		}
		close(service.stopFlush)
		<-service.flushDone
		if service.batcher != nil {
			service.closeErr = service.batcher.Close()
		}
		if service.ledger != nil {
			if err := service.ledger.Close(); service.closeErr == nil {
				service.closeErr = err
			}
		}
	})
	return service.closeErr
}

var _ Coordinator = (*Service)(nil)
