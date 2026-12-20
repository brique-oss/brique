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

// execution/execution_loop.go
//
// Execution family: turns validated intentions into effective activation.
//
// Design-aligned contract (see execution.md + design doc):
// - ExecutionLoop.InChan receives BOTH Intentions and Responses (from Comm)
// - Intention dispatch is 2-level:
//   - Type == "user"      => spawn a job goroutine (loop never blocks)
//   - Type == "execution" => handle internal execution capabilities synchronously (no job, no pending)
// - Response: correlate to waiting user job via pending[IntentionID]
// - Execution performs NO IO, NO crypto, NO direct process comms, NO routing.
//   All side-effects and transport are mediated exclusively through Comm.
//
// NOTE: This file is orchestration-only. Wrapper process supervision/build
// is implemented via internal execution capabilities + wrapper runtime tables,
// but any actual OS operations are delegated to lower layers.

import (
	"path/filepath"
	"strings"
	"sync"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/security/admission"
	"brique_engine/engine/shared"
)

// forwardQueueSize bounds the ordered queue of wrapper-bound responses.
const forwardQueueSize = 64

// pendingEntry is the rendezvous between a waiting job and the responses
// correlated to its intention.
//
// Contract:
//   - `ch` has capacity 1 and is only ever written by `deliver`.
//   - an intermediate `running` response never displaces a message already
//     buffered (the buffered one will refresh the waiter's silence timer).
//   - the first terminal response always reaches the waiter: it replaces a
//     buffered `running`, and any later response is rejected as a duplicate.
type pendingEntry struct {
	ch       chan circulation.Message
	mu       sync.Mutex
	terminal bool
	// admission is set when the waiter is a child derived under an external
	// admission: only a reply bound to that same admission may satisfy it.
	admission *admission.Context
}

func newPendingEntry() *pendingEntry {
	return &pendingEntry{ch: make(chan circulation.Message, 1)}
}

// deliver hands msg to the waiter. It returns false only when msg is a
// response arriving after the terminal one (duplicate).
func (p *pendingEntry) deliver(msg circulation.Message) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.terminal {
		return false
	}
	if msg.Kind == circulation.ValueKindResponse && msg.Response.Status == circulation.ValueStatusRunning {
		select {
		case p.ch <- msg:
		default:
			// A message is already buffered; it will wake the waiter.
		}
		return true
	}
	p.terminal = true
	select {
	case p.ch <- msg:
		return true
	default:
	}
	// Buffer holds a stale running response: replace it. Only deliver writes
	// to ch and it holds mu, so the slot freed here cannot be taken by anyone
	// else.
	select {
	case <-p.ch:
	default:
	}
	p.ch <- msg
	return true
}

// -----------------------------
// ExecutionLoop (junction.FamilyLoop)
// -----------------------------

type ExecutionLoop struct {
	frame *junction.ContextRegistry
	// deliveryIn is the protected family boundary. in is the private decoded
	// work queue used only after Delivery validation.
	deliveryIn chan junction.Delivery
	cfg        ExecutionCfg

	// pending maps IntentionID -> response channel for the waiting job.
	pMu     sync.RWMutex
	pending map[string]*pendingEntry

	// fwd carries responses bound to wrapper callers toward Comm, in order,
	// without discarding the authority received at the family boundary.
	// A single forwarder goroutine drains it so emission may block on Comm
	// without ever blocking the inbox loop nor reordering responses.
	fwd chan junction.Delivery

	// jobSem bounds simultaneous user jobs; nil => unlimited.
	jobSem chan struct{}

	// externalRequests binds an executing admitted DSL root request to its
	// authenticated response construction. Wrapper-backed external roots remain closed.
	externalRequestMu sync.RWMutex
	externalRequests  map[string]junction.Delivery

	// hot-path caches (see execution_cache.go)
	execCaches

	// wrapper OS processes spawned by this loop (see execution_proc.go)
	procMu sync.Mutex
	procs  map[string]*wrapperProc

	// capacity cache (disk-backed, lazy)
	capMu    sync.RWMutex
	capCache map[string]CapEntry
	capRoot  string // <contextDir>/capacity

	// lifecycle
	stateMu sync.RWMutex
	state   shared.FamilyState
	done    chan struct{}
	once    sync.Once
	wg      sync.WaitGroup
}

// newExecutionLoop
//
// Functional role (Brique DSL):
// - initialize execution loop state, parse execution config, prime caches, and create wrapper runtime table entries.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - allocates execution runtime state, channels, caches, and wrapper state entries in the shared frame.
//
// Inputs:
// - frame: context registry pointer
// - engineCfg: EngineConfig[execution] raw map
//
//
// Outputs:
// - returns `*ExecutionLoop`.
//
//
// Contract:
// - Wrapper state table entries are created for configured wrappers, but no goroutine or wrapper process is started.
// - Reuses `frame.Wrappers` when already allocated and overwrites entries for configured wrapper names.

func newExecutionLoop(frame *junction.ContextRegistry, cfg ExecutionCfg) *ExecutionLoop {
	l := &ExecutionLoop{
		frame:            frame,
		cfg:              cfg,
		deliveryIn:       make(chan junction.Delivery, 16),
		pending:          make(map[string]*pendingEntry),
		fwd:              make(chan junction.Delivery, forwardQueueSize),
		externalRequests: make(map[string]junction.Delivery),

		capCache: make(map[string]CapEntry),
		capRoot:  "",

		state: shared.FamilyInitializing,
		done:  make(chan struct{}),
	}

	if cfg.MaxConcurrentJobs > 0 {
		l.jobSem = make(chan struct{}, cfg.MaxConcurrentJobs)
	}

	if frame.Wrappers == nil {
		frame.Wrappers = make(map[string]*junction.WrapperState)
	}

	// Initialize wrapper state table for configured wrappers.
	for i := range cfg.Wrappers {
		w := cfg.Wrappers[i]
		if w.Name == "" {
			continue
		}
		frame.Wrappers[w.Name] = &junction.WrapperState{ProcState: junction.ProcUnknown}
	}

	return l
}

// InChan
//
// Functional role (Brique DSL):
// - expose execution family ingress channel.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
//
//
// Outputs:
// - returns the protected family boundary (`chan junction.Delivery`).
//
//
// Contract:
// - Returns the same inbox channel for the lifetime of the loop.

func (l *ExecutionLoop) InChan() chan junction.Delivery { return l.deliveryIn }

// State
//
// Functional role (Brique DSL):
// - read execution lifecycle state under lock.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - acquires and releases the lifecycle state read lock.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
//
//
// Outputs:
// - returns `shared.FamilyState`.
//
//
// Contract:
// - Snapshot is lock-consistent at read time.

func (l *ExecutionLoop) State() shared.FamilyState {
	l.stateMu.RLock()
	defer l.stateMu.RUnlock()
	return l.state
}

// Start
//
// Functional role (Brique DSL):
// - >sequence:
//   - no-op when already running or permanently stopped
//   - derive capability root from current context dir
//   - start inbox loop goroutine
//   - transition lifecycle state to running
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none.
//
// State/Storage Effects:
// - sets `l.capRoot` from the current context dir when available.
// - launches the inbox goroutine.
// - mutates lifecycle state to `shared.FamilyRunning`.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
//
//
// Outputs:
// - no direct return value; observable outputs are side effects defined in this function.
//
//
// Contract:
// - Already-running instances are left unchanged.
// - Stopped instances are not restarted.
// - `capRoot` is refreshed from `frame.ContextDir` only when a non-empty context dir is available.

func (l *ExecutionLoop) Start() {
	l.stateMu.Lock()
	if l.state == shared.FamilyRunning {
		l.stateMu.Unlock()
		return
	}
	if l.state == shared.FamilyStopped {
		//no restart of same instance
		l.stateMu.Unlock()
		return
	}

	// Capacity descriptors are loaded lazily from disk and cached.
	// Source of truth: <contextDir>/capacity/<capName>.json
	if l.frame != nil && strings.TrimSpace(l.frame.ContextDir) != "" {
		l.capRoot = filepath.Join(l.frame.ContextDir, capacityDirName)
	}

	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		l.forwardLoop()
	}()

	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		l.loopInbox()
	}()

	l.state = shared.FamilyRunning
	l.stateMu.Unlock()
}

// Stop
//
// Functional role (Brique DSL):
// - >sequence:
//   - close lifecycle done channel once
//   - abandon all pending waits
//   - request wrapper shutdown best effort
//   - wait bounded time for workers to exit
//   - transition lifecycle state to stopped
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - wrapper stop intentions may be emitted indirectly by `stopAllWrappersBestEffort`.
// - On error:
//   - none.
//
// State/Storage Effects:
// - closes lifecycle `done` once.
// - clears pending waits.
// - requests wrapper shutdown best effort.
// - waits for worker goroutines with a bounded timeout.
// - mutates lifecycle state to `shared.FamilyStopped`.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
//
//
// Outputs:
// - no direct return value; observable outputs are side effects defined in this function.
//
//
// Contract:
// - Stop signal emission is idempotent via `once`, but repeated calls can still re-run pending abandonment and wrapper-stop best effort logic.
// - Shutdown waiting is bounded to 5 seconds; the loop is marked stopped even if some worker goroutines remain blocked past the timeout.

func (l *ExecutionLoop) Stop() {
	l.once.Do(func() { close(l.done) })

	// Context stop is authoritative:
	// - no new jobs
	// - abandon all pending waits
	l.abandonAllPending()

	// Best-effort wrapper shutdown ordering (design: via execution intention),
	// but keeps it non-blocking and traceable.
	l.stopAllWrappersBestEffort()

	done := make(chan struct{})
	go func() { l.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		//avoid hard deadlock
	}

	l.stateMu.Lock()
	l.state = shared.FamilyStopped
	l.stateMu.Unlock()
}

// Suspend
//
// Functional role (Brique DSL):
// - expose suspension hook; current implementation is a no-op.
//
//
// Expected Message Fields:
// - none.
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none.
// - On error:
//   - none.
//
// State/Storage Effects:
// - none.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
//
//
// Outputs:
// - no direct return value and no side effects.
//
//
// Contract:
// - Intentionally unused.

func (l *ExecutionLoop) Suspend() {
	// Not used.
}

// loopInbox
//
// Functional role (Brique DSL):
// - >sequence:
//   - read execution inbox until done or channel close
//   - branch on message kind:
//     - `intention` -> emit family-enter trace then dispatch by target type
//     - `response` -> dispatch correlated response
//     - otherwise -> ignore
//
//
// Expected Message Fields:
// - message fields consumed directly or indirectly:
//   - `kind`
//   - `intention`
//   - `intention.intentionid`
//   - `intention.correlation.parent_intention_id`
//   - `intention.correlation.root_intention_id`
//   - `response`
//   - `response.intentionid`
//
// Expected Params Keys/values:
// - params keys consumed indirectly via dispatched handlers:
//   - `circulation.KeyErrorText`
//   - `circulation.KeyMessage`
//
// Produced Response Fields:
// - Valid:
//   - response fields may be emitted indirectly by dispatched handlers.
// - On error:
//   - response fields may be emitted indirectly by dispatched handlers.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Trace:
// - Valid:
//   - trace fields may be emitted indirectly by `sendToTrace`.
// - On error:
//   - trace fields may be emitted indirectly by `sendToTrace`.
//
// Produced Outbound Message:
// - Valid:
//   - outbound response, intention, and trace messages may be emitted indirectly by dispatched handlers.
// - On error:
//   - outbound response and trace messages may be emitted indirectly by dispatched handlers.
//
// State/Storage Effects:
// - reads from the execution inbox until shutdown.
// - may dispatch user jobs on goroutines.
// - may deliver responses to pending channels indirectly via `dispatchResponse`.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - stream from execution in-channel
//
//
// Outputs:
// - no direct return value; observable outputs are side effects of dispatched handlers only.
//
//
// Contract:
// - Main long-lived execution loop.
// - Exits silently on inbox channel close or loop shutdown.

func (l *ExecutionLoop) loopInbox() {
	for {
		select {
		case <-l.done:
			return
		case delivery, ok := <-l.deliveryIn:
			if !ok {
				return
			}
			l.handleInboxDeliverySafely(delivery)
		}
	}
}

// handleInboxDeliverySafely serves one delivery; a panic costs that delivery only.
func (l *ExecutionLoop) handleInboxDeliverySafely(delivery junction.Delivery) {
	defer shared.Recover(l.answerPanicDelivery(delivery))
	l.handleInboxDelivery(delivery)
}

func (l *ExecutionLoop) handleInboxDelivery(delivery junction.Delivery) {
	msg, valid := delivery.Message()
	if !valid {
		return
	}
	if _, external := delivery.ExternalAdmission(); external {
		if msg.Kind == circulation.ValueKindResponse {
			if _, _, _, wrapperReturn := delivery.ExternalWrapperReturn(); wrapperReturn {
				l.handleInboxMessageAuthorized(msg, delivery)
				return
			}
			if l.derivedReplyForWaiter(msg, delivery) {
				l.handleInboxMessageAuthorized(msg, delivery)
				return
			}
			l.sendToTrace(circulation.ValueKindResponse, msg.Response.IntentionID, "", "", circulation.ValueTraceFamilyError)
			return
		}
		parentID, rootID := "", ""
		intentionID := ""
		if msg.Kind == circulation.ValueKindIntention {
			intentionID = msg.Intention.IntentionID
			parentID, rootID = executionCorrelationIDs(msg.Intention)
		} else if msg.Kind == circulation.ValueKindResponse {
			intentionID = msg.Response.IntentionID
		}
		// A private implementation dispatch already passed the capability's
		// authorization and resolution, including any as_owner derivation.
		// Only accept the relay at the wrapper's own Execution boundary.
		if wrapper, marked := delivery.ExternalWrapperDispatch(); marked && msg.Kind == circulation.ValueKindIntention {
			if l.wrapperIsLocal(wrapper) {
				l.handleInboxMessageAuthorized(msg, delivery)
			} else {
				l.emitExternalExecutionError(delivery, circulation.ValueCodeConfiguration, "wrapper not configured in execution config")
			}
			return
		}
		if err := l.authorizeExternalExecution(delivery); err != nil {
			l.sendToTrace(msg.Kind, intentionID, parentID, rootID, circulation.ValueTraceFamilyError)
			l.refuseExternalExecution(delivery, err)
			return
		}
		// The user capacity is the authorization unit. Its server-owned DSL runs
		// with local engine authority; the caller does not need to know or hold
		// permissions for the capacity's transitive implementation resources.
		l.handleInboxMessageAuthorized(msg, delivery)
		return
	}
	if l.refuseUnadmittedProtected(msg) {
		return
	}
	l.handleInboxMessageAuthorized(msg, delivery)
}

// derivedReplyForWaiter reports whether an externally admitted response is the
// answer to a child this loop derived under that very admission. Any other
// admitted response is refused.
func (l *ExecutionLoop) derivedReplyForWaiter(msg circulation.Message, delivery junction.Delivery) bool {
	bound, external := delivery.ExternalAdmission()
	if !external || bound == nil {
		return false
	}
	entry, ok := l.lookupPending(strings.TrimSpace(msg.Response.IntentionID))
	return ok && entry != nil && entry.admission == bound
}

func (l *ExecutionLoop) handleInboxMessageAuthorized(msg circulation.Message, source ...junction.Delivery) {
	switch msg.Kind {
	case circulation.ValueKindIntention:
		parentID, rootID := executionCorrelationIDs(msg.Intention)
		l.sendToTrace(circulation.ValueKindIntention, msg.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilyEnter)
		l.dispatchIntentionAuthorized(msg, source...)
	case circulation.ValueKindResponse:
		// Routing is non-blocking and runs inline so responses keep
		// their arrival order. Only emission toward Comm, which may
		// block, is handed to the ordered forwarder.
		if fwd, ok := l.routeResponse(msg, source...); ok {
			if len(source) == 1 {
				delivery, err := junction.Forward(source[0], fwd)
				if err != nil {
					l.sendToTrace(circulation.ValueKindResponse, msg.Response.IntentionID, "", "", circulation.ValueTraceFamilyError)
					return
				}
				l.enqueueForward(delivery)
				return
			}
			l.enqueueForward(l.frame.MustDelivery(fwd))
		}
	default:
		// ignore
	}
}

// dispatchIntentionAuthorized
//
// Functional role (Brique DSL):
// - >switch `intention.to.type`:
//   - `execution` -> handle internal execution capability synchronously, then emit family-exit trace
//   - `user` -> spawn async user job and emit family-exit trace when job completes
//   - otherwise -> emit invalid-type error response and family-exit trace
//
//
// Expected Message Fields:
// - message fields consumed directly or indirectly:
//   - `intention`
//   - `intention.intentionid`
//   - `intention.to`
//   - `intention.to.type`
//   - `intention.correlation.parent_intention_id`
//   - `intention.correlation.root_intention_id`
//
// Expected Params Keys/values:
// - params keys consumed indirectly via delegated handlers:
//   - `circulation.KeyErrorText`
//   - `circulation.KeyMessage`
//
// Produced Response Fields:
// - Valid:
//   - response fields may be emitted indirectly by `handleExecutionIntention` or `runUserJobAuthorized`.
// - On error:
//   - response.intentionid via `errorResp` on invalid intention type.
//   - response.to via `errorResp`.
//   - response.from via `errorResp`.
//   - response.status via `errorResp`.
//   - response.error.origin via `errorResp`.
//   - response.error.code via `errorResp`.
//   - response.error.message via `errorResp`.
//   - response.error.details via `errorResp`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none directly from this function.
// - On error:
//   - `circulation.KeyReason`
//   - `type`
//
// Produced Trace:
// - Valid:
//   - emits family-enter traces for accepted intentions.
//   - delegated handlers may emit additional family-exit, await, pending, or wrapper-related traces.
// - On error:
//   - emits family-error traces for invalid intention types and may still emit the matching family-exit trace.
//
// Produced Outbound Message:
// - Valid:
//   - delegated handlers may emit execution responses, wrapper-bound intentions, awaited responses, or trace messages.
// - On error:
//   - emits one error response to Comm for invalid intention types plus the associated trace traffic.
//
// State/Storage Effects:
// - may launch one user-job goroutine.
//
// Inputs:
// - receiver `l *ExecutionLoop`.
// - msg: intention message
//
//
// Outputs:
// - no direct return value; observable outputs are side effects of dispatched handlers only.
//
//
// Contract:
// - User intentions are processed asynchronously; internal execution intentions stay in-loop and synchronous.
// - Invalid intention types emit exactly one error response before returning.

func (l *ExecutionLoop) dispatchIntentionAuthorized(msg circulation.Message, source ...junction.Delivery) {
	in := msg.Intention
	parentID, rootID := executionCorrelationIDs(in)
	// Second-level dispatch on Intention.Type
	switch in.To.Type {
	case circulation.ValueTypeExecution:
		// Internal execution capabilities are handled synchronously.
		l.handleExecutionIntention(in)
		l.sendToTrace(circulation.ValueKindIntention, msg.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilyExit)
		return

	case circulation.ValueTypeUser:
		// Bounded, non-blocking admission: a saturated loop refuses explicitly
		// instead of queueing (a job waiting on a child it would starve of a
		// slot must never deadlock).
		if !l.acquireJob() {
			l.sendToTrace(circulation.ValueKindIntention, msg.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilySaturated)
			busy := errorResp(in,
				circulation.ValueCodeUnavailable,
				circulation.BusyDetails(),
				"execution loop busy",
			)
			// Sent apart from the dispatch loop, which goes on reading its inbox while Comm takes the
			// answer; Comm never waits without an end on a context (contextOfferWait), so the send ends.
			l.wg.Add(1)
			go func() {
				defer l.wg.Done()
				if len(source) == 1 {
					if _, admitted := source[0].ExternalAdmission(); admitted {
						response, reservation, err := junction.BindExternalResponse(source[0], busy)
						if err == nil && !l.emitDeliveryToComm(response) && reservation.Valid() {
							_ = reservation.Abort()
						}
						return
					}
				}
				l.emitResponseError(busy)
			}()
			l.sendToTrace(circulation.ValueKindIntention, msg.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilyExit)
			return
		}
		// Spawn job: do not block inbox.
		l.wg.Add(1)
		go func(m circulation.Message, delivery []junction.Delivery) {
			defer l.wg.Done()
			defer l.releaseJob()
			// Declared last, so it runs first: the answer leaves while the job slot is held.
			defer shared.Recover(func(text string) {
				l.answerPanic(m.Intention, delivery...)(text)
				l.sendToTrace(circulation.ValueKindIntention, m.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilyExit)
			})
			l.runUserJobAuthorized(m, delivery...)
			l.sendToTrace(circulation.ValueKindIntention, m.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilyExit)
		}(msg, source)
		return

	default:
		// Fail-closed: unknown intention type -> explicit error response (caller gets feedback).
		l.emitResponseError(errorResp(in,
			circulation.ValueCodeInvalid,
			map[string]any{circulation.KeyReason: circulation.ValueReasonInvalidMsgType, "type": in.To.Type},
			"invalid intention type",
		))
		l.sendToTrace(circulation.ValueKindIntention, msg.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilyExit)
		return
	}
}
