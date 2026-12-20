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

package reflexive

import (
	"sync"
	"time"

	"brique_engine/engine/circulation"
)

// Some Reflexive operations may last (rebuilding or updating the meaning projection of a large instance). Their caller
// gives up after 10 s of silence (wrapper/Wrapper.md §9.1), so while one works its caller hears a `running` every
// heartbeatPeriod, as it would from a wrapper capacity. A `running` never follows the final answer: both go through
// emitToComm, which ends the heartbeat of the intention before it sends its final answer.

// heartbeatPeriod is the period of the `running` of a long Reflexive operation (the BRIQUE_HEARTBEAT_MS of the wrappers).
var heartbeatPeriod = 3 * time.Second

// longReflexiveCaps are the operations whose caller hears a heartbeat.
var longReflexiveCaps = map[string]bool{"meaning.update": true, "meaning.rebuild": true}

type reflexiveHeartbeat struct {
	mu   sync.Mutex
	over bool
}

// startHeartbeat sends the caller of `in` a `running` every heartbeatPeriod until the returned function is called or the
// final answer of `in` has left. A caller that does not wait, and an externally admitted request, hear none.
func (l *ReflexiveLoop) startHeartbeat(in circulation.Intention) (stop func()) {
	if !in.AwaitResponse || !longReflexiveCaps[in.To.Cap] {
		return func() {}
	}
	if _, external := l.externalRequest(in.IntentionID); external {
		return func() {}
	}
	beat := &reflexiveHeartbeat{}
	l.heartbeats.Store(in.IntentionID, beat)
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(heartbeatPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				beat.mu.Lock()
				if !beat.over {
					l.emitToComm(circulation.Message{Kind: circulation.ValueKindResponse, Response: circulation.Response{
						IntentionID: in.IntentionID, To: in.From, From: in.To, Status: circulation.ValueStatusRunning,
						Payload: map[string]any{},
					}})
				}
				beat.mu.Unlock()
			case <-done:
				return
			case <-l.done:
				return
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			<-finished
			l.heartbeats.Delete(in.IntentionID)
		})
	}
}

// endHeartbeat is called before the final answer of an intention leaves: no `running` may follow it.
func (l *ReflexiveLoop) endHeartbeat(response circulation.Response) {
	if response.Status == circulation.ValueStatusRunning {
		return
	}
	if value, ok := l.heartbeats.Load(response.IntentionID); ok {
		beat := value.(*reflexiveHeartbeat)
		beat.mu.Lock()
		beat.over = true
		beat.mu.Unlock()
	}
}
