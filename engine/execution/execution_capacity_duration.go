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

package execution

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"brique_engine/engine/configuration"
)

// A capacity bounds its own run (wrapper/Wrapper.md §9.1). Its descriptor may declare how long it may run, in
// brique.max_duration_s; without it a capacity runs for at most DefaultCapacityDuration. The engine passes the bounds that
// the capacities of a wrapper declare to that wrapper when it starts, in BRIQUE_CAPACITY_MAX_DURATION_MS; the library answers
// `timeout` past the bound. A DSL capacity is bounded the same way by the engine.

const (
	// DefaultCapacityDuration is the longest run of a capacity that declares no brique.max_duration_s.
	DefaultCapacityDuration = 2 * time.Minute
	// MaxCapacityDurationS is the largest brique.max_duration_s a descriptor may declare (48 h): a capacity that waits for
	// a person (input.request, 24 h by default) must be able to outlive its own deadline.
	MaxCapacityDurationS = 172800
	// envCapacityDurations carries the declared bounds of the capacities of a wrapper: capacity key -> ms.
	envCapacityDurations = "BRIQUE_CAPACITY_MAX_DURATION_MS"
	// maxContextDepth bounds the walk of the child Contexts of a wrapper's boundary.
	maxContextDepth = 32
)

// capacityMaxDuration reads brique.max_duration_s of a descriptor: the bound and whether a valid one is declared. A value that
// is not an integer from 1 to MaxCapacityDurationS is not a bound.
func capacityMaxDuration(brique map[string]any) (time.Duration, bool) {
	raw, present := brique[configuration.KeyCapMaxDurationS]
	if !present {
		return 0, false
	}
	value, ok := raw.(float64)
	if !ok || value != float64(int64(value)) || value < 1 || value > MaxCapacityDurationS {
		return 0, false
	}
	return time.Duration(value) * time.Second, true
}

// wrapperCapacityDurations collects the bounds declared by the capacities a wrapper serves: the descriptors of its boundary
// Context and of every child Context below it whose brique.wrapper names it. The key is the capacity name, prefixed by its
// Context path relative to the boundary and a "/" when it has one, as the wrapper libraries look it up.
func wrapperCapacityDurations(boundaryDir, wrapper string) map[string]int64 {
	out := map[string]int64{}
	if strings.TrimSpace(boundaryDir) == "" || strings.TrimSpace(wrapper) == "" {
		return out
	}
	var walk func(dir, rel string, depth int)
	walk = func(dir, rel string, depth int) {
		if depth > maxContextDepth {
			return
		}
		capacities, _ := filepath.Glob(filepath.Join(dir, "capacity", "*.json"))
		for _, path := range capacities {
			raw, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			var doc map[string]any
			if json.Unmarshal(raw, &doc) != nil {
				continue
			}
			brique := getBriqueSection(doc)
			if brique == nil || strings.TrimSpace(synStr(brique, configuration.KeyCapWrp)) != wrapper {
				continue
			}
			name := strings.TrimSpace(synStr(brique, configuration.KeyCapName))
			limit, declared := capacityMaxDuration(brique)
			if name == "" || !declared {
				continue
			}
			key := name
			if rel != "" {
				key = rel + "/" + name
			}
			out[key] = limit.Milliseconds()
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, entry := range entries {
			if !entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			child := filepath.Join(dir, entry.Name())
			if _, err := os.Stat(filepath.Join(child, "context.json")); err != nil {
				continue // only child Contexts, never code, build or data directories
			}
			childRel := entry.Name()
			if rel != "" {
				childRel = rel + "/" + entry.Name()
			}
			walk(child, childRel, depth+1)
		}
	}
	walk(boundaryDir, "", 0)
	return out
}

// capacityDurationsEnv is the value of BRIQUE_CAPACITY_MAX_DURATION_MS for a wrapper; empty when none of its capacities
// declares a bound.
func capacityDurationsEnv(boundaryDir, wrapper string) string {
	durations := wrapperCapacityDurations(boundaryDir, wrapper)
	if len(durations) == 0 {
		return ""
	}
	raw, err := json.Marshal(durations)
	if err != nil {
		return ""
	}
	return string(raw)
}
