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

package junction

import (
	"testing"
	"unsafe"

	"brique_engine/engine/circulation"
)

// Every family queue reserves its places as Deliveries, so an empty place
// costs the size of a Delivery. It must stay two words wide whatever the
// message weighs, and sharing the message behind a pointer must not let one
// holder change what another one reads.
func TestADeliveryIsTwoWordsAndNoHolderCanChangeAnotherOnesMessage(t *testing.T) {
	if size, limit := unsafe.Sizeof(Delivery{}), 2*unsafe.Sizeof(uintptr(0)); size > limit {
		t.Fatalf("Delivery is %d bytes, want at most %d: each empty queue place would cost a whole message", size, limit)
	}

	authority := MustLocalAuthority("test")
	source := circulation.Message{Kind: circulation.ValueKindIntention, TS: "t0"}
	source.Intention.IntentionID = "first"
	delivery, err := NewLocalDelivery(authority, source)
	if err != nil {
		t.Fatal(err)
	}

	source.Intention.IntentionID = "changed-by-the-sender"
	if got, _ := delivery.Message(); got.Intention.IntentionID != "first" {
		t.Fatalf("the sender changed the delivered message after sending it: %q", got.Intention.IntentionID)
	}

	read, _ := delivery.Message()
	read.Intention.IntentionID = "changed-by-a-reader"
	read.TS = "t1"
	if got, _ := delivery.Message(); got.Intention.IntentionID != "first" || got.TS != "t0" {
		t.Fatalf("a reader changed the delivered message: %+v", got)
	}

	rewritten := circulation.Message{Kind: circulation.ValueKindIntention, TS: "t2"}
	rewritten.Intention.IntentionID = "forwarded"
	forwarded, err := Forward(delivery, rewritten)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := delivery.Message(); got.Intention.IntentionID != "first" {
		t.Fatalf("forwarding changed the original delivery: %q", got.Intention.IntentionID)
	}
	if got, _ := forwarded.Message(); got.Intention.IntentionID != "forwarded" {
		t.Fatalf("forwarded delivery carries %q", got.Intention.IntentionID)
	}

	if _, valid := (Delivery{}).Message(); valid {
		t.Fatal("the zero Delivery exposes a message")
	}
}
