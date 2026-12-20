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

package shared

import (
	"os"
	"runtime/debug"
)

// EngineGCPercent is the collector target the engine runs with when GOGC is
// not set. Go's default of 100 makes a collection start each time the heap has
// grown by its live size. An engine at rest holds a small live heap (about
// 16 KiB per Context), so under a burst of messages it would collect very
// often. On 32 Contexts with an interface and eight clients, 400 brought the
// p95 from about 370 to 260 µs in every profile, with throughput up by about
// 6 %, and left the peak memory of 10,000 Contexts unchanged. The price: a
// large live heap may grow to five times its size between collections
// instead of two. Set GOGC (or GOMEMLIMIT) to trade latency for memory.
const EngineGCPercent = 400

// ApplyEngineGC sets the engine collector target unless the operator chose one
// with GOGC, which always wins. It returns the target in force.
func ApplyEngineGC() int {
	if value, set := os.LookupEnv("GOGC"); set && value != "" {
		current := debug.SetGCPercent(-1)
		debug.SetGCPercent(current)
		return current
	}
	debug.SetGCPercent(EngineGCPercent)
	return EngineGCPercent
}
