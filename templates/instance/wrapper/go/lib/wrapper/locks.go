/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package wrapper

import (
	"sort"
	"sync"
)

// KeyedLocks coordinates short sections on named resources. Its zero value is ready to use.
type KeyedLocks struct {
	mu      sync.Mutex
	entries map[string]*criticalEntry
}

// criticalEntry is the lock of one key and the number of goroutines that hold it or wait for it.
type criticalEntry struct {
	lock    chan struct{}
	holders int
}

// Critical acquires distinct keys in order and returns an idempotent release function.
// If yield is supplied, it releases the caller's slot while acquisition is blocked
// and returns a function that restores the slot.
func (locks *KeyedLocks) Critical(yield func() func(), keys ...string) (release func()) {
	unique := make(map[string]struct{}, len(keys))
	for _, key := range keys {
		unique[key] = struct{}{}
	}
	ordered := make([]string, 0, len(unique))
	for key := range unique {
		ordered = append(ordered, key)
	}
	sort.Strings(ordered)
	entries := make([]*criticalEntry, 0, len(ordered))
	for _, key := range ordered {
		locks.mu.Lock()
		if locks.entries == nil {
			locks.entries = make(map[string]*criticalEntry)
		}
		entry := locks.entries[key]
		if entry == nil {
			entry = &criticalEntry{lock: make(chan struct{}, 1)}
			locks.entries[key] = entry
		}
		entry.holders++
		locks.mu.Unlock()
		select {
		case entry.lock <- struct{}{}:
		default:
			if yield == nil {
				entry.lock <- struct{}{}
			} else {
				resume := yield()
				entry.lock <- struct{}{}
				resume()
			}
		}
		entries = append(entries, entry)
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			for i := len(entries) - 1; i >= 0; i-- {
				<-entries[i].lock
				locks.mu.Lock()
				entries[i].holders--
				if entries[i].holders == 0 && locks.entries[ordered[i]] == entries[i] {
					delete(locks.entries, ordered[i])
				}
				locks.mu.Unlock()
			}
		})
	}
}

func (locks *KeyedLocks) len() int {
	locks.mu.Lock()
	defer locks.mu.Unlock()
	return len(locks.entries)
}
