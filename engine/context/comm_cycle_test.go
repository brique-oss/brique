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

package context

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

func cycleDescriptor(t *testing.T, dir, name string, children []string) {
	t.Helper()
	data, _ := json.Marshal(map[string]any{
		"brique": map[string]any{"ctx_name": name, "ctx_version": "1", "engine_version": "0.0.0", "children_list": children,
			"engine_config": map[string]any{"communication": map[string]any{}, "execution": map[string]any{},
				"matter":    map[string]any{"max_handlers": 2},
				"reflexive": map[string]any{"projection_sync_interval_ms": 0, "projection_verify_interval_ms": 0, "projection_sync_on_edit": false},
				"trace":     map[string]any{"enabled": false}}},
		"objective": map[string]any{"name": name}, "functional": map[string]any{}, "subjective": map[string]any{},
	})
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "context.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func cycleStacks(fns ...string) map[string]int {
	var buf bytes.Buffer
	_ = pprof.Lookup("goroutine").WriteTo(&buf, 1)
	out := map[string]int{}
	for _, block := range strings.Split(buf.String(), "\n\n") {
		var c int
		fmt.Sscanf(block, "%d @", &c)
		for _, fn := range fns {
			if strings.Contains(block, fn) {
				out[fn] += c
			}
		}
	}
	return out
}

// A burst of Matter intentions whose callers live in the same Context (as a DSL step of that Context
// calling its own Matter). Every hop of the cycle is a blocking channel send without a deadline:
// Comm.loopInterContextIngress -> Matter.deliveryIn ; Matter (busy answer, handlers) -> Comm.in ;
// Comm.loopContextIngress -> forwardToContext(self) -> Comm.ctxIn.
// A burst of calls from a Context to its own families never freezes it (review X1-01): every hop of the cycle
// Comm -> family -> Comm -> the Context itself gives up after a short wait instead of waiting for ever.
func TestASameContextBurstDoesNotFreezeTheContext(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "root")
	cycleDescriptor(t, dir, "root", []string{"c"})
	cycleDescriptor(t, filepath.Join(dir, "c"), "c", nil)
	reg := junction.NewContextCommRegistry()
	root, err := NewContextLoop(dir, shared.RootContextID, reg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		done := make(chan struct{})
		go func() { root.Stop(); close(done) }()
		select {
		case <-done:
		case <-time.After(20 * time.Second):
			t.Error("root.Stop did not return within 20s")
		}
	}()
	target := shared.ContextAddr("/root/c")
	ingress, ok := reg.ResolveCh(target)
	if !ok {
		t.Fatal("no ctxIn for /root/c")
	}
	var accepted, refused atomic.Int64
	for i := 0; i < 300; i++ {
		msg := circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
			IntentionID: fmt.Sprintf("burst-%d", i), AwaitResponse: true,
			From:   circulation.Address{Context: "/root/c", Type: circulation.ValueTypeUser},
			To:     circulation.Address{Context: "/root/c", Type: circulation.ValueTypeMatter, Cap: "matter.read"},
			Params: map[string]any{"matter_id": "absent"},
		}}
		select {
		case ingress <- contextTestEnvelope(msg):
			accepted.Add(1)
		case <-time.After(500 * time.Millisecond):
			refused.Add(1)
		}
		if refused.Load() >= 3 {
			break
		}
	}
	t.Logf("burst: accepted=%d refused=%d", accepted.Load(), refused.Load())
	time.Sleep(3 * time.Second) // nothing is sent any more: a transient congestion would drain here
	probe := circulation.Message{Kind: circulation.ValueKindIntention, Intention: circulation.Intention{
		IntentionID: "probe", AwaitResponse: true,
		From: circulation.Address{Context: "/root", Type: circulation.ValueTypeUser},
		To:   circulation.Address{Context: "/root/c", Type: circulation.ValueTypeReflexive, Cap: "read.state"},
	}}
	select {
	case ingress <- contextTestEnvelope(probe):
	case <-time.After(time.Second):
		stacks := cycleStacks("(*CommLoop).forwardToContext", "(*CommLoop).loopInterContextIngress", "(*MatterLoop).emitDeliveryToComm", "(*MatterLoop).loopIngress")
		t.Fatalf("3 s after a burst of %d calls, /root/c accepts nothing: goroutines blocked %v", accepted.Load(), stacks)
	}
}
