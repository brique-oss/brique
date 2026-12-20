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
	"time"

	"brique_engine/engine/circulation"
)

// A response to a signed request that finds the queue toward its peer full has not left: it is signed, its
// replay record is written, and the caller on the peer waits for it. Refusing it, as an intention is refused,
// would tell nobody: the caller would wait for the expiry of its request (wire.MaxLifetime, 5 minutes). It is
// therefore offered again, after a growing pause, until signedResponseRetryWindow has passed since the first
// refusal; past it, it is dropped and traced. Only a response that was never sent is offered again: a send whose
// outcome is unknown is not repeated, as it may have arrived.
var (
	signedResponseRetryWindow = 30 * time.Second
	signedResponseRetryFirst  = 25 * time.Millisecond
	signedResponseRetryMax    = time.Second
)

// retrySignedResponse schedules a new offer of a response refused for a full queue, or drops it once its window
// has passed. The response is not pending meanwhile.
func (l *CommLoop) retrySignedResponse(item signedExternalEgressItem) {
	now := time.Now()
	if item.retryUntil.IsZero() {
		item.retryUntil = now.Add(signedResponseRetryWindow)
	}
	if item.Interface == "" || !now.Before(item.retryUntil) {
		l.sendToTrace(item.Message, circulation.ValueTraceCommReject, "signed_external_queue_full", "protected external queue for this peer stayed full: response dropped")
		return
	}
	pause := signedResponseRetryFirst << item.retryAttempt
	if pause <= 0 || pause > signedResponseRetryMax {
		pause = signedResponseRetryMax
	}
	item.retryAttempt++
	time.AfterFunc(pause, func() { l.offerSignedResponseAgain(item) })
}

// offerSignedResponseAgain puts a response refused for a full queue back in front of its interface.
func (l *CommLoop) offerSignedResponseAgain(item signedExternalEgressItem) {
	select {
	case <-l.done:
		l.sendToTrace(item.Message, circulation.ValueTraceCommReject, circulation.ValueReasonContextStopped, "communication loop is stopping")
		return
	default:
	}
	runtime := l.ifaces[item.Interface]
	if runtime == nil || runtime.SignedExternalEgress == nil || runtime.State().Status != InterfaceRunning {
		l.sendToTrace(item.Message, circulation.ValueTraceCommReject, "signed_external_interface_unavailable", "protected external interface is unavailable; exact response remains cached")
		return
	}
	if !l.rememberSignedExternal(item) {
		l.sendToTrace(item.Message, circulation.ValueTraceCommReject, "signed_external_pending_full", "signed external pending capacity reached")
		return
	}
	switch l.offerSignedEgress(runtime, item) {
	case offerAccepted:
	case offerStopped:
		l.forgetSignedExternal(item.Key, item.Envelope)
		l.sendToTrace(item.Message, circulation.ValueTraceCommReject, circulation.ValueReasonContextStopped, "communication loop is stopping")
	default:
		l.forgetSignedExternal(item.Key, item.Envelope)
		l.retrySignedResponse(item)
	}
}
