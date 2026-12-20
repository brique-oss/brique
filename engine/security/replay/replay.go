/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package replay

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"sync"
	"time"
)

type State string

const (
	StateReserved       State = "reserved"
	StateDispatched     State = "dispatched"
	StateRunning        State = "running"
	StateCompleted      State = "completed"
	StateRejected       State = "rejected"
	StateOutcomeUnknown State = "outcome_unknown"
)

type ReservationKind string

const (
	ReservationNew       ReservationKind = "new"
	ReservationDuplicate ReservationKind = "duplicate"
	ReservationConflict  ReservationKind = "conflict"
)

var (
	ErrClosed      = errors.New("replay ledger is closed")
	ErrUnavailable = errors.New("replay ledger is unavailable")
	ErrSaturated   = errors.New("replay ledger is saturated")
	// ErrQuota is ErrSaturated for one principal: it holds as much of the ledger as it
	// may, the others are unaffected.
	ErrQuota = fmt.Errorf("%w: principal quota", ErrSaturated)
	// ErrNotCached means the transition was recorded but its envelope was not kept: the response
	// cache is full, in total or for this principal. The response is still sent; a duplicate of
	// the request then gets no cached copy (a final answer is recorded as outcome_unknown, a
	// stable refusal). It is never a reason to drop the response.
	ErrNotCached  = errors.New("replay ledger recorded the response without caching it")
	ErrNotFound   = errors.New("replay entry not found")
	ErrTransition = errors.New("invalid replay state transition")
)

type Key struct {
	AudienceInstanceID string
	PrincipalID        string
	IntentionID        string
}

// Compact writes the current complete index to an empty replacement file,
// syncs it, invokes install while the ledger is locked, then switches future
// appends to that descriptor. install must atomically place the already-synced
// file at its durable journal location and sync the containing directory.
func (ledger *Ledger) Compact(replacement *os.File, install func() error) error {
	_, err := ledger.compact(replacement, install, nil)
	return err
}

// CompactDropping is Compact that also forgets the entries that are finished and no
// longer need to be remembered: terminal, and past their retention at now. It is the
// only way entries leave the ledger and the only way the journal shrinks, so it is what
// keeps a long-running instance from saturating. The dropped entries are removed from
// the index only after the replacement is durably installed.
func (ledger *Ledger) CompactDropping(replacement *os.File, install func() error, now time.Time) (int, error) {
	return ledger.compact(replacement, install, func(entry Entry) bool { return isDroppable(entry, now) })
}

// StaleUnfinishedAfter is how long after its retention an entry that never finished is
// kept before it is forgotten. A request cannot be authenticated again once it has
// expired, so such an entry no longer protects anything; the delay only leaves room for
// a very long job to deliver its answer.
const StaleUnfinishedAfter = 24 * time.Hour

// isDroppable reports whether an entry may be forgotten at now: a finished one once its
// retention is over, an unfinished one only a day later.
func isDroppable(entry Entry, now time.Time) bool {
	if terminal(entry.State) {
		return !now.Before(entry.RetainUntil)
	}
	return !now.Before(entry.RetainUntil.Add(StaleUnfinishedAfter))
}

// Footprint reports what a maintenance pass needs to decide: how many entries, how
// many of them could be dropped at now, and how large the journal is.
func (ledger *Ledger) Footprint(now time.Time) (entries, droppable int, journalBytes int64) {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	for _, entry := range ledger.entries {
		if isDroppable(entry, now) {
			droppable++
		}
	}
	return len(ledger.entries), droppable, ledger.journalSize
}

// Limits returns the bounds this ledger enforces.
func (ledger *Ledger) Limits() Limits { return ledger.limits }

func (ledger *Ledger) compact(replacement *os.File, install func() error, drop func(Entry) bool) (int, error) {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if err := ledger.available(); err != nil {
		return 0, err
	}
	if replacement == nil || install == nil {
		return 0, fmt.Errorf("replacement file and install callback are required")
	}
	oldInfo, err := ledger.file.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat active replay journal: %w", err)
	}
	newInfo, err := replacement.Stat()
	if err != nil {
		return 0, fmt.Errorf("stat replacement replay journal: %w", err)
	}
	if !newInfo.Mode().IsRegular() || newInfo.Size() != 0 || os.SameFile(oldInfo, newInfo) {
		return 0, fmt.Errorf("replacement replay journal must be a distinct empty regular file")
	}

	keys := make([]Key, 0, len(ledger.entries)+len(ledger.remembered))
	var dropped []Key
	dropping := make(map[Key]bool)
	for key, entry := range ledger.entries {
		if drop != nil && drop(entry) {
			dropped = append(dropped, key)
			if !ledger.shouldRemember(entry) {
				continue
			}
			dropping[key] = true
		}
		keys = append(keys, key)
	}
	for key := range ledger.remembered {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].AudienceInstanceID != keys[j].AudienceInstanceID {
			return keys[i].AudienceInstanceID < keys[j].AudienceInstanceID
		}
		if keys[i].PrincipalID != keys[j].PrincipalID {
			return keys[i].PrincipalID < keys[j].PrincipalID
		}
		return keys[i].IntentionID < keys[j].IntentionID
	})
	var compactedSize int64
	for _, key := range keys {
		hash, remembered := ledger.remembered[key]
		var record journalRecord
		switch {
		case remembered:
			record = rememberRecord(key, hash)
		case dropping[key]:
			record = rememberRecord(key, ledger.entries[key].RequestHash)
		default:
			record = recordFromEntry(ledger.entries[key])
			record.Operation = operationCheckpoint
		}
		framed, err := frameRecord(record)
		if err != nil {
			return 0, err
		}
		if compactedSize+int64(len(framed)) > ledger.limits.MaxJournalBytes {
			return 0, ErrSaturated
		}
		if err := writeFull(replacement, framed); err != nil {
			return 0, fmt.Errorf("write compacted replay journal: %w", err)
		}
		compactedSize += int64(len(framed))
	}
	if err := replacement.Sync(); err != nil {
		return 0, fmt.Errorf("sync compacted replay journal: %w", err)
	}
	if _, err := replacement.Seek(0, io.SeekEnd); err != nil {
		return 0, fmt.Errorf("seek compacted replay journal: %w", err)
	}
	var undurable error
	if err := install(); errors.Is(err, ErrInstallNotDurable) {
		undurable = err // in place: switch to it, then stop (below)
	} else if err != nil {
		return 0, fmt.Errorf("install compacted replay journal: %w", err)
	}
	oldFile := ledger.file
	ledger.file = replacement
	ledger.syncFile = replacement.Sync
	ledger.unsynced = false
	ledger.journalSize = compactedSize
	for _, key := range dropped {
		entry := ledger.entries[key]
		if ledger.shouldRemember(entry) {
			ledger.remembered[key] = entry.RequestHash
		}
		ledger.cachedBytes -= cachedSize(entry)
		ledger.remove(key)
	}
	_ = oldFile.Close()
	if undurable != nil {
		ledger.failed = undurable
		return len(dropped), fmt.Errorf("install compacted replay journal: %w", undurable)
	}
	return len(dropped), nil
}

type Entry struct {
	Key              Key
	RequestHash      string
	State            State
	ExpiresAt        time.Time
	RetainUntil      time.Time
	LatestRunning    []byte
	TerminalEnvelope []byte
	refusalOnly      bool
	expiring         bool
}

func (entry Entry) clone() Entry {
	entry.LatestRunning = append([]byte(nil), entry.LatestRunning...)
	entry.TerminalEnvelope = append([]byte(nil), entry.TerminalEnvelope...)
	return entry
}

type Reservation struct {
	Kind  ReservationKind
	Entry Entry
}

type Limits struct {
	MaxEntries int
	// MaxEntriesPerPrincipal bounds how much of the ledger one principal can hold, so that
	// requests that are accepted and never answered cannot starve the others. Zero means
	// no per-principal bound.
	MaxEntriesPerPrincipal int
	// RateQuota lets a principal's announced rate raise its share to what that rate needs over the
	// life of an entry (ReserveOptions). False keeps MaxEntriesPerPrincipal for everyone.
	RateQuota              bool
	MaxJournalBytes        int64
	MaxCachedResponseBytes int64
	// MaxCachedBytesPerPrincipal bounds the cached response bytes of one principal, so that one
	// peer reading large answers cannot fill the cache every peer shares. Zero means no bound.
	MaxCachedBytesPerPrincipal int64
	MaxEnvelopeBytes           int
}

func DefaultLimits() Limits {
	return Limits{
		MaxEntries:                 100_000,
		MaxEntriesPerPrincipal:     25_000,
		RateQuota:                  true,
		MaxJournalBytes:            512 << 20,
		MaxCachedResponseBytes:     128 << 20,
		MaxCachedBytesPerPrincipal: 32 << 20,
		MaxEnvelopeBytes:           4 << 20,
	}
}

type Ledger struct {
	mu      sync.Mutex
	file    *os.File
	limits  Limits
	entries map[Key]Entry
	// Historical admissions retain only the identifier and signed hash. They
	// are charged to the journal byte limit, outside the live request quotas.
	remembered       map[Key]string
	keepIntentionIDs bool
	journalSize      int64
	perPrincipal     map[string]int   // entries held by each principal
	perPrincipalSize map[string]int64 // cached response bytes held by each principal
	cachedBytes      int64
	failed           error
	closed           bool
	syncFile         func() error
	// unsynced is true while the journal holds records that were written but not yet
	// synchronized: the transitions that follow a reservation. A reservation is never
	// acknowledged before its synchronization, and one synchronization persists every
	// record written before it, so they cost nothing of their own (see appendTransition).
	unsynced bool
}

func Open(file *os.File, limits Limits) (*Ledger, error) {
	return open(file, limits, true)
}

// OpenKeepingIntentionIDs keeps compact proofs after HTTP replay and response
// caching expire. A later file can carry the identifier of an HTTP admission.
func OpenKeepingIntentionIDs(file *os.File, limits Limits) (*Ledger, error) {
	ledger, err := Open(file, limits)
	if err != nil {
		return nil, err
	}
	ledger.keepIntentionIDs = true
	return ledger, nil
}

// VerifyJournal checks a cold journal without truncating or publishing it.
func VerifyJournal(file *os.File, limits Limits) error {
	_, err := open(file, limits, false)
	return err
}

func open(file *os.File, limits Limits, repairTail bool) (*Ledger, error) {
	if file == nil {
		return nil, fmt.Errorf("replay journal file is required")
	}
	if err := validateLimits(limits); err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat replay journal: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("replay journal is not a regular file")
	}
	ledger := &Ledger{file: file, limits: limits, entries: make(map[Key]Entry), remembered: make(map[Key]string), perPrincipal: make(map[string]int), perPrincipalSize: make(map[string]int64), syncFile: file.Sync}
	if err := ledger.recover(repairTail); err != nil {
		return nil, err
	}
	return ledger, nil
}

func (ledger *Ledger) Close() error {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if ledger.closed {
		return nil
	}
	ledger.closed = true
	var syncErr error
	if ledger.unsynced && ledger.failed == nil {
		syncErr = ledger.syncFile()
	}
	if err := ledger.file.Close(); err != nil {
		return err
	}
	return syncErr
}

func (ledger *Ledger) Reserve(key Key, requestHash string, expiresAt, retainUntil time.Time) (Reservation, error) {
	results := ledger.reserveBatch([]reserveRequest{{
		key: key, requestHash: requestHash, expiresAt: expiresAt, retainUntil: retainUntil,
	}})
	return results[0].reservation, results[0].err
}

type reserveRequest struct {
	key         Key
	requestHash string
	expiresAt   time.Time
	retainUntil time.Time
	refusalOnly bool
	// expiring: the envelope expires, so the entry is not remembered once dropped.
	expiring bool
	// quota, when above the ledger's MaxEntriesPerPrincipal, is the share this principal may hold:
	// what its announced rate needs over the life of an entry.
	quota int
}

type reserveResult struct {
	reservation Reservation
	err         error
}

func (ledger *Ledger) reserveBatch(requests []reserveRequest) []reserveResult {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	results := make([]reserveResult, len(requests))
	if err := ledger.available(); err != nil {
		for index := range results {
			results[index].err = err
		}
		return results
	}
	pending := make(map[Key]Entry)
	pendingByPrincipal := make(map[string]int)
	type durableResult struct {
		index int
		entry Entry
	}
	durable := make([]durableResult, 0, len(requests))
	for index, request := range requests {
		if err := validateKey(request.key); err != nil {
			results[index].err = err
			continue
		}
		if !validHash(request.requestHash, "bmr1_") {
			results[index].err = fmt.Errorf("request hash is invalid")
			continue
		}
		if request.expiresAt.IsZero() || request.retainUntil.Before(request.expiresAt) {
			results[index].err = fmt.Errorf("invalid replay retention interval")
			continue
		}
		existing, found := pending[request.key]
		if !found {
			existing, found = ledger.entries[request.key]
		}
		if !found {
			if hash, remembered := ledger.remembered[request.key]; remembered {
				existing, found = Entry{Key: request.key, RequestHash: hash, State: StateOutcomeUnknown}, true
			}
		}
		if found {
			kind := ReservationDuplicate
			if existing.RequestHash != request.requestHash {
				kind = ReservationConflict
			}
			results[index].reservation = Reservation{Kind: kind, Entry: existing.clone()}
			continue
		}
		if len(ledger.entries)+len(pending) >= ledger.limits.MaxEntries {
			results[index].err = ErrSaturated
			continue
		}
		limit := ledger.limits.MaxEntriesPerPrincipal
		if limit > 0 && ledger.limits.RateQuota && request.quota > limit {
			limit = request.quota
		}
		if limit > 0 && ledger.perPrincipal[request.key.PrincipalID]+pendingByPrincipal[request.key.PrincipalID] >= limit {
			results[index].err = ErrQuota
			continue
		}
		entry := Entry{
			Key: request.key, RequestHash: request.requestHash, State: StateReserved,
			ExpiresAt: request.expiresAt.UTC(), RetainUntil: request.retainUntil.UTC(),
			refusalOnly: request.refusalOnly, expiring: request.expiring,
		}
		if err := ledger.appendRecord(recordFromEntry(entry)); err != nil {
			results[index].err = err
			if !errors.Is(err, ErrSaturated) {
				ledger.failed = err
				break
			}
			continue
		}
		pending[request.key] = entry
		pendingByPrincipal[request.key.PrincipalID]++
		durable = append(durable, durableResult{index: index, entry: entry})
	}
	if ledger.failed != nil {
		failure := fmt.Errorf("%w: %v", ErrUnavailable, ledger.failed)
		for index := range results {
			_, dependsOnPending := pending[requests[index].key]
			if dependsOnPending || (results[index].err == nil && results[index].reservation.Kind == "") {
				results[index].reservation = Reservation{}
				results[index].err = failure
			}
		}
		return results
	}
	if len(durable) == 0 {
		return results
	}
	if err := ledger.syncFile(); err != nil {
		ledger.failed = err
		failure := fmt.Errorf("sync replay journal: %w", err)
		for index := range results {
			if _, dependsOnPending := pending[requests[index].key]; dependsOnPending {
				results[index].reservation = Reservation{}
				results[index].err = failure
			}
		}
		return results
	}
	ledger.unsynced = false
	for _, item := range durable {
		ledger.put(item.entry.Key, item.entry)
		results[item.index].reservation = Reservation{Kind: ReservationNew, Entry: item.entry.clone()}
	}
	return results
}

func (ledger *Ledger) MarkDispatched(key Key, requestHash string) error {
	return ledger.transition(key, requestHash, StateDispatched, nil)
}

func (ledger *Ledger) RecordRunning(key Key, requestHash string, signedEnvelope []byte) error {
	return ledger.transition(key, requestHash, StateRunning, signedEnvelope)
}

func (ledger *Ledger) Complete(key Key, requestHash string, signedEnvelope []byte) error {
	return ledger.transition(key, requestHash, StateCompleted, signedEnvelope)
}

func (ledger *Ledger) Reject(key Key, requestHash string, signedEnvelope []byte) error {
	return ledger.transition(key, requestHash, StateRejected, signedEnvelope)
}

func (ledger *Ledger) MarkOutcomeUnknown(key Key, requestHash string) error {
	return ledger.transition(key, requestHash, StateOutcomeUnknown, nil)
}

func (ledger *Ledger) Lookup(key Key) (Entry, bool) {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	entry, found := ledger.entries[key]
	return entry.clone(), found
}

func (ledger *Ledger) PurgeExpired(now time.Time) (int, error) {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if err := ledger.available(); err != nil {
		return 0, err
	}
	removed := 0
	for key, entry := range ledger.entries {
		if !terminal(entry.State) || now.Before(entry.RetainUntil) {
			continue
		}
		record := journalRecord{Format: journalFormat, Version: journalVersion, Operation: operationDelete, keyFields: keyFieldsFrom(key)}
		if ledger.shouldRemember(entry) {
			record = rememberRecord(key, entry.RequestHash)
		}
		if err := ledger.appendDurable(record); err != nil {
			return removed, err
		}
		if ledger.shouldRemember(entry) {
			ledger.remembered[key] = entry.RequestHash
		}
		ledger.cachedBytes -= cachedSize(entry)
		ledger.remove(key)
		removed++
	}
	return removed, nil
}

// shouldRemember: only a request whose envelope never expires (an intention file) leaves a proof
// once its entry is dropped. An expiring envelope cannot be presented again after its expiry, and
// the security time floor keeps the clock from making it fresh again (decision A of A2-01).
func (ledger *Ledger) shouldRemember(entry Entry) bool {
	return ledger.keepIntentionIDs && !entry.refusalOnly && !entry.expiring
}

func (ledger *Ledger) transition(key Key, requestHash string, next State, envelope []byte) error {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if err := ledger.available(); err != nil {
		return err
	}
	entry, found := ledger.entries[key]
	if !found {
		return ErrNotFound
	}
	if entry.RequestHash != requestHash {
		return fmt.Errorf("%w: request hash mismatch", ErrTransition)
	}
	if !allowedTransition(entry.State, next) {
		return fmt.Errorf("%w: %s -> %s", ErrTransition, entry.State, next)
	}
	if len(envelope) > ledger.limits.MaxEnvelopeBytes {
		return fmt.Errorf("cached response exceeds %d bytes", ledger.limits.MaxEnvelopeBytes)
	}
	updated := entry.clone()
	updated.State = next
	switch next {
	case StateRunning:
		updated.LatestRunning = append([]byte(nil), envelope...)
	case StateCompleted, StateRejected:
		updated.LatestRunning = nil
		updated.TerminalEnvelope = append([]byte(nil), envelope...)
	case StateOutcomeUnknown:
		updated.LatestRunning = nil
		updated.TerminalEnvelope = nil
	}
	newCached := ledger.cachedBytes - cachedSize(entry) + cachedSize(updated)
	principalSize := ledger.perPrincipalSize[key.PrincipalID] - cachedSize(entry) + cachedSize(updated)
	notCached := false
	if newCached > ledger.limits.MaxCachedResponseBytes ||
		(ledger.limits.MaxCachedBytesPerPrincipal > 0 && principalSize > ledger.limits.MaxCachedBytesPerPrincipal) {
		// The transition is recorded without its envelope: the response is sent all the same.
		notCached = true
		updated.LatestRunning = nil
		if next == StateCompleted || next == StateRejected {
			updated.State = StateOutcomeUnknown
			updated.TerminalEnvelope = nil
		}
		newCached = ledger.cachedBytes - cachedSize(entry) + cachedSize(updated)
	}
	if err := ledger.appendTransition(recordFromEntry(updated)); err != nil {
		return err
	}
	ledger.put(key, updated)
	ledger.cachedBytes = newCached
	if notCached {
		return ErrNotCached
	}
	return nil
}

// FlushUnsynced synchronizes the records that transitions wrote since the last
// synchronization. It does nothing when there are none.
func (ledger *Ledger) FlushUnsynced() error {
	ledger.mu.Lock()
	defer ledger.mu.Unlock()
	if ledger.closed || ledger.failed != nil || !ledger.unsynced {
		return nil
	}
	if err := ledger.syncFile(); err != nil {
		ledger.failed = err
		return fmt.Errorf("sync replay journal: %w", err)
	}
	ledger.unsynced = false
	return nil
}

func (ledger *Ledger) available() error {
	if ledger.closed {
		return ErrClosed
	}
	if ledger.failed != nil {
		return fmt.Errorf("%w: %v", ErrUnavailable, ledger.failed)
	}
	return nil
}

func allowedTransition(current, next State) bool {
	switch current {
	case StateReserved:
		return next == StateDispatched || next == StateRejected || next == StateOutcomeUnknown
	case StateDispatched:
		return next == StateRunning || next == StateCompleted || next == StateRejected || next == StateOutcomeUnknown
	case StateRunning:
		return next == StateRunning || next == StateCompleted || next == StateRejected || next == StateOutcomeUnknown
	default:
		return false
	}
}

func terminal(state State) bool {
	return state == StateCompleted || state == StateRejected || state == StateOutcomeUnknown
}

func cachedSize(entry Entry) int64 {
	return int64(len(entry.LatestRunning) + len(entry.TerminalEnvelope))
}

func validateLimits(limits Limits) error {
	if limits.MaxEntries <= 0 || limits.MaxJournalBytes <= 0 || limits.MaxCachedResponseBytes < 0 || limits.MaxEnvelopeBytes <= 0 {
		return fmt.Errorf("invalid replay ledger limits")
	}
	return nil
}

// put stores an entry and keeps the per-principal count right; remove is its inverse.
// They are the only places that change which keys the index holds.
func (ledger *Ledger) put(key Key, entry Entry) {
	previous, held := ledger.entries[key]
	if !held {
		ledger.perPrincipal[key.PrincipalID]++
	}
	ledger.addPrincipalSize(key.PrincipalID, cachedSize(entry)-cachedSize(previous))
	ledger.entries[key] = entry
}

func (ledger *Ledger) remove(key Key) {
	previous, held := ledger.entries[key]
	if !held {
		return
	}
	delete(ledger.entries, key)
	ledger.addPrincipalSize(key.PrincipalID, -cachedSize(previous))
	if ledger.perPrincipal[key.PrincipalID]--; ledger.perPrincipal[key.PrincipalID] <= 0 {
		delete(ledger.perPrincipal, key.PrincipalID)
	}
}

func (ledger *Ledger) addPrincipalSize(principal string, delta int64) {
	if ledger.perPrincipalSize == nil {
		ledger.perPrincipalSize = make(map[string]int64)
	}
	if ledger.perPrincipalSize[principal] += delta; ledger.perPrincipalSize[principal] <= 0 {
		delete(ledger.perPrincipalSize, principal)
	}
}
