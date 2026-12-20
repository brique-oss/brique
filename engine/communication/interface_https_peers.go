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

package comm

import (
	"errors"
	"sync"
)

// Signed messages leave an HTTPS interface through one writer per peer (review B-03). Each peer endpoint has its own
// short queue and goroutine, so the messages to one peer keep their order, and a peer that does not answer delays
// only the messages to itself: the interface's writer hands each item on at once and never waits for a send.

const (
	// signedPeerQueue is how many signed messages may wait for one peer; past it a message to that peer is refused
	// at once (errSignedPeerQueueFull), as a full interface queue is.
	signedPeerQueue = 16
	// maxSignedPeerWriters bounds the writers of one interface. Endpoints come from the signed policy, so this is
	// far above a real configuration; past it, messages to further endpoints are sent by the interface's writer
	// itself, as before.
	maxSignedPeerWriters = 256
)

// errSignedPeerQueueFull refuses a signed message whose peer already has a full queue.
var errSignedPeerQueueFull = errors.New("signed external queue for this peer is full")

type signedPeerWriters struct {
	mu      sync.Mutex
	writers map[string]chan signedExternalEgressItem
}

// dispatchSignedExternal hands item to the writer of its peer, creating it on first use. It never blocks.
func (h *HttpsInterface) dispatchSignedExternal(item signedExternalEgressItem) {
	peers := &h.signedPeers
	peers.mu.Lock()
	queue, ok := peers.writers[item.Endpoint]
	if !ok && len(peers.writers) < maxSignedPeerWriters {
		if peers.writers == nil {
			peers.writers = make(map[string]chan signedExternalEgressItem)
		}
		queue = make(chan signedExternalEgressItem, signedPeerQueue)
		peers.writers[item.Endpoint] = queue
		go h.signedPeerWriter(queue)
		ok = true
	}
	peers.mu.Unlock()
	if !ok {
		h.reportSignedExternal(item, h.sendSignedExternal(item))
		return
	}
	select {
	case queue <- item:
	default:
		h.reportSignedExternal(item, InterfaceEgressOutcome{Definitive: true, Err: errSignedPeerQueueFull})
	}
}

// signedPeerWriter sends the messages of one peer in order until the interface stops (Close also cancels a send
// in flight).
func (h *HttpsInterface) signedPeerWriter(queue <-chan signedExternalEgressItem) {
	for {
		select {
		case <-h.done:
			return
		case item := <-queue:
			h.reportSignedExternal(item, h.sendSignedExternal(item))
		}
	}
}

func (h *HttpsInterface) reportSignedExternal(item signedExternalEgressItem, outcome InterfaceEgressOutcome) {
	if h.rt != nil && h.rt.ReportSignedExternalOutcome != nil {
		h.rt.ReportSignedExternalOutcome(item, outcome)
	}
}
