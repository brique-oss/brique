// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package wrapper

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A capacity bounds its own run (Wrapper.md §9.1, "Maximum duration of a capacity"): past its maximum duration the caller is answered
// `timeout` at once, a `running` of the call is not sent any more, and the result the hosted code returns later is dropped. The bound is the
// one its descriptor declares (brique.max_duration_s), passed by the engine in BRIQUE_CAPACITY_MAX_DURATION_MS, or BRIQUE_MAX_DURATION_MS.

// capacityDurations reads BRIQUE_CAPACITY_MAX_DURATION_MS: capacity key -> milliseconds. An invalid value or entry is ignored, like a
// tolerant setting: the capacity then runs with BRIQUE_MAX_DURATION_MS.
func capacityDurations() map[string]time.Duration {
	out := map[string]time.Duration{}
	raw := os.Getenv("BRIQUE_CAPACITY_MAX_DURATION_MS")
	if raw == "" {
		return out
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var values map[string]any
	if err := decoder.Decode(&values); err != nil {
		return out
	}
	for key, value := range values {
		number, isNumber := value.(json.Number)
		if !isNumber {
			continue
		}
		if ms, err := number.Int64(); err == nil && ms > 0 {
			out[key] = time.Duration(ms) * time.Millisecond
		}
	}
	return out
}

// capacityKey is the key of a capacity in BRIQUE_CAPACITY_MAX_DURATION_MS: its name, prefixed by its rel_ctx and a "/" when it has one.
func capacityKey(relContext, name string) string {
	relContext = normalizeContext(relContext)
	if relContext == "" {
		return name
	}
	return relContext + "/" + name
}

var (
	durationsOnce sync.Once
	durations     map[string]time.Duration
)

// maxDuration is the longest run of one capacity.
func maxDuration(relContext, name string) time.Duration {
	durationsOnce.Do(func() { durations = capacityDurations() })
	if limit, ok := durations[capacityKey(relContext, name)]; ok {
		return limit
	}
	return time.Duration(settingInt("BRIQUE_MAX_DURATION_MS")) * time.Millisecond
}

// callState is one capacity call: its context ends at its maximum duration, and exactly one final answer leaves for it.
type callState struct {
	ctx      context.Context
	cancel   context.CancelFunc
	answered atomic.Bool
}

func newCallState(parent context.Context, limit time.Duration) *callState {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, limit)
	return &callState{ctx: ctx, cancel: cancel}
}

// claim reserves the final answer of the call; it is true once only.
func (c *callState) claim() bool { return c != nil && c.answered.CompareAndSwap(false, true) }

// over says the final answer of the call has left: a `running` must not follow it.
func (c *callState) over() bool { return c != nil && c.answered.Load() }
