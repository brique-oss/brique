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
	"testing"
	"time"

	"brique_engine/engine/circulation"
)

// A long Reflexive operation (meaning.update, meaning.rebuild) tells its caller it works every heartbeatPeriod, and no
// `running` follows its final answer; another operation, or a caller that does not wait, hears none.
func TestALongReflexiveOperationSaysRunningUntilItsFinalAnswer(t *testing.T) {
	previous := heartbeatPeriod
	heartbeatPeriod = 10 * time.Millisecond
	t.Cleanup(func() { heartbeatPeriod = previous })
	l, commCh, _ := newReflexiveLoopHarness(t)
	in := circulation.Intention{
		IntentionID: "update-1", AwaitResponse: true,
		To:   circulation.Address{Context: "/ctx/reflexive-a", Cap: "meaning.update", Type: circulation.ValueTypeReflexive},
		From: circulation.Address{Context: "/ctx/caller", Cap: "caller", Type: circulation.ValueTypeUser},
	}
	stop := l.startHeartbeat(in)
	time.Sleep(60 * time.Millisecond)
	l.emitResponseOK(in, map[string]any{"ok": true}) // the final answer, while the heartbeat still runs
	time.Sleep(40 * time.Millisecond)
	stop()

	var statuses []string
	for drained := false; !drained; {
		select {
		case msg := <-commCh:
			statuses = append(statuses, msg.Response.Status)
		default:
			drained = true
		}
	}
	if len(statuses) < 3 || statuses[len(statuses)-1] != circulation.ValueStatusOK {
		t.Fatalf("caller heard %v, want running then the final answer last", statuses)
	}
	for _, status := range statuses[:len(statuses)-1] {
		if status != circulation.ValueStatusRunning {
			t.Fatalf("caller heard %v", statuses)
		}
	}

	for _, other := range []circulation.Intention{
		{IntentionID: "read-1", AwaitResponse: true, To: circulation.Address{Cap: "read.state"}},
		{IntentionID: "update-2", AwaitResponse: false, To: circulation.Address{Cap: "meaning.update"}},
	} {
		l.startHeartbeat(other)()
	}
	time.Sleep(40 * time.Millisecond)
	if len(commCh) != 0 {
		t.Fatalf("%d message(s) for an operation without a heartbeat", len(commCh))
	}
}
