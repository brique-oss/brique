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

// communication/comm_loop.go
//
// Comm family (minimal, concrete) with interface implementations selected by kind.
//
// Doctrine (as agreed):
// - ContextLoop owns the Comm family InChan and the ContextRegistry (frame).
// - EngineConfig[shared.FamilyCommunication] contains ONLY: trust / scope / interfaces.
// - Comm creates its internal channels, including its family InChan (ContextLoop wires via l.InChan()).
// - Comm registers/unregisters the context ctxIn into the global registry (CtxCommReg).
//   ctxIn is used for inter-context addressing within the same Brique instance.
// - External interfaces are implemented per driver (ws/http/https), selected by cfg.Driver.
// - Start synchronously acquires readiness resources; Running is never published
//   before bind/certificate/route registration succeeds.
// - Directions declares only the long-lived loops owned by the context. Websocket
//   ingress remains owned by the instance-wide shared listener.
// - CommLoop remains agnostic of concrete interface kinds: implementations are provided
//   via a registry of constructors (factories) keyed by kind.
// - Comm relays external control commands (stop/restart child) into frame.CtrlIn.
// - Start/Stop are called directly by ContextLoop.
//
// NOTE: circulation.Message now carries structured Intention/Response
// so CommLoop must not unmarshal/marshal JSON except at interface boundaries.

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/junction"
	"brique_engine/engine/security/audit"
	"brique_engine/engine/security/limits"
	"brique_engine/engine/security/refusal"
	"brique_engine/engine/shared"
)

// -----------------------------
// CommLoop (junction.FamilyLoop)
// -----------------------------

type CommLoop struct {
	// Frame owned by ContextLoop; Comm keeps only a pointer.
	frame *junction.ContextRegistry

	// Family ingress from the context (owned/created by ContextLoop).
	in chan junction.Delivery

	// Parsed config for this context.
	cfg CommCfg

	// Injectable security clock used by signed ingress/egress tests.
	externalReplyNow func() time.Time

	// ctxIn is the COMM ingress channel addressable by other contexts via CtxCommReg.
	ctxIn chan junction.Delivery

	// ingress is the global ingress channel fed by interface ReadLoop.
	ingress               chan *IngressItem
	signedExternalIngress chan signedExternalIngressItem
	signedTransportEgress chan signedExternalEgressItem
	signedTransportBound  bool

	// limiter holds the request rate of every principal that calls this instance.
	limiter     *limits.Limiter
	limiterOnce sync.Once

	// interfaceOutcomes decouples physical transport reporting from routing.
	// Failures are rare, but processing them on a dedicated Comm goroutine
	// prevents a driver WriteLoop from re-entering its own egress queue.
	interfaceOutcomes      chan interfaceEgressReport
	signedExternalOutcomes chan signedExternalEgressReport
	signedExternalMu       sync.Mutex
	signedExternalPending  map[string]signedExternalEgressItem
	pendingSweepInterval   time.Duration
	browserUIMu            sync.RWMutex
	browserUI              map[string]func(circulation.Message) error
	browserLocalUI         map[string]browserLocalUIRoute
	browserPublicUI        map[string]browserPublicUIRoute

	// Interface runtimes (IO surface for impls).
	ifaces map[string]*InterfaceRuntime

	// Lifecycle
	stateMu sync.RWMutex
	state   shared.FamilyState
	done    chan struct{}
	once    sync.Once
	wg      sync.WaitGroup
}

// rateLimiter is made on first use, so that a loop built any way always has one.
func (l *CommLoop) rateLimiter() *limits.Limiter {
	l.limiterOnce.Do(func() { l.limiter = limits.New(nil) })
	return l.limiter
}

// NewCommLoop
//
// Functional role (Brique DSL):
// - >sequence:
//   - parse communication config from engine_cfg
//   - allocate comm runtime channels and lifecycle primitives
//   - build interface runtimes from declared interfaces + driver factories
//   - wire interface ingress/egress channels into CommLoop
//   - return initialized CommLoop (not started)
//
//
// Expected Message Fields:
// - none (function does not read message envelope fields directly).
//
// Expected Params Keys/values:
// - none (no `msg.Intention.Params[...]` key consumed directly in this function).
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
// - allocates Comm loop channels, lifecycle state, and interface runtimes in memory.
//
// Inputs:
// - frame: runtime context registry pointer
// - engineCfg: EngineConfig[FamilyComm] raw map
//
//
// Outputs:
// - returns `*CommLoop`.
//
//
// Contract:
// - Unknown or failing interface drivers are skipped during construction; no goroutine or registry registration happens here.

// ingressBufferOf: the configured size of the ingress channel, or the default.
func ingressBufferOf(cfg CommCfg) int {
	if cfg.IngressBuffer > 0 {
		return cfg.IngressBuffer
	}
	return defaultIngressBuffer
}

func NewCommLoop(frame *junction.ContextRegistry, engineCfg map[string]any) *CommLoop {
	cfg := ParseCommCfg(engineCfg)
	var signedExternalIngress chan signedExternalIngressItem
	var signedTransportEgress chan signedExternalEgressItem
	if frame != nil && shared.IsRootContext(frame.CtxId) && frame.CtxCommReg != nil {
		if provider, ok := any(frame.CtxCommReg).(junction.SecurityRuntimeProvider); ok && provider.SecurityRuntime() != nil {
			signedExternalIngress = make(chan signedExternalIngressItem, 64)
			signedTransportEgress = make(chan signedExternalEgressItem, 16)
		}
	}
	l := &CommLoop{
		frame: frame,
		cfg:   cfg,
		// Runtime-owned channels (created by Comm):
		in:                    make(chan junction.Delivery, 16),
		ctxIn:                 make(chan junction.Delivery, 16),
		signedExternalIngress: signedExternalIngress,
		signedTransportEgress: signedTransportEgress,
		pendingSweepInterval:  time.Second,

		ifaces:           make(map[string]*InterfaceRuntime),
		externalReplyNow: time.Now,

		state: shared.FamilyInitializing,
		done:  make(chan struct{}),
	}
	if signedTransportEgress != nil {
		l.signedExternalOutcomes = make(chan signedExternalEgressReport, 16)
	}

	l.warnAboutInterfaces()

	// Build interface runtimes and attach concrete implementations based on Kind.
	for _, ic := range cfg.Ifaces {
		name := ic.Name
		if name == "" {
			continue
		}

		// Resolve factory by kind and construct a configured runtime (impl/state).
		f, ok := resolveInterfaceFactory(ic.Driver)
		if !ok || f == nil {
			// No factory for this kind: skip for now.
			continue
		}
		rt, err := f(frame, ic)
		if err != nil || rt == nil || rt.Impl == nil {
			continue
		}
		if !allowedDeploymentListener(frame, rt.Impl) {
			continue
		}

		if rt.Name == "" {
			rt.Name = ic.Name
		}
		if rt.Type == "" {
			rt.Type = ic.Type
		}
		if rt.Driver == "" {
			rt.Driver = ic.Driver
		}
		if rt.Cfg.Name == "" && rt.Cfg.Type == "" && rt.Cfg.Driver == "" && rt.Cfg.Config == nil {
			rt.Cfg = ic
		}

		// Inject wiring owned by CommLoop.
		if l.signedExternalIngress != nil && rt.Driver == "https" && rt.Type == EndpointOuterCtx {
			rt.SignedExternalIngress = l.signedExternalIngress
			rt.SignedExternalNow = l.externalReplyTime
			rt.ReportSignedExternalPreAdmission = l.auditUnauthenticated
		}
		directions := rt.Impl.Directions()
		// WS receives through the shared listener, outside the driver ReadLoop.
		// An HTTPS server with signed ingress bypasses this unsigned queue.
		if rt.Driver == "ws" || (directions.ReadLoop && rt.SignedExternalIngress == nil) {
			if l.ingress == nil {
				l.ingress = make(chan *IngressItem, ingressBufferOf(cfg))
			}
			rt.Ingress = l.ingress
		}
		egressPlaces, egressWait := egressSettings(cfg, rt.Cfg)
		rt.egressWait = egressWait
		rt.Egress = make(chan circulation.Message, egressPlaces)
		if rt.Driver == "https" && directions.WriteLoop {
			rt.SignedExternalEgress = make(chan signedExternalEgressItem, egressPlaces)
			if l.signedExternalOutcomes == nil {
				l.signedExternalOutcomes = make(chan signedExternalEgressReport, 16)
			}
		}
		if rt.Type == EndpointWrapper {
			rt.WrapperEgress = make(chan wrapperInterfaceEgressItem, egressPlaces)
		}
		rt.PrepareEgress = l.prepareInterfaceEgress
		rt.ReportEgressOutcome = l.enqueueInterfaceEgressOutcome
		rt.ReportSignedExternalOutcome = l.enqueueSignedExternalEgressOutcome
		if directions.WriteLoop && l.interfaceOutcomes == nil {
			l.interfaceOutcomes = make(chan interfaceEgressReport, 16)
		}

		l.ifaces[name] = rt
	}

	return l
}

// Bridges are installed outside the Context constructor and can appear after
// Start. Publish the channel to the bridge only once its consumer can start.
func (l *CommLoop) bridgeIngress() chan<- *IngressItem {
	l.stateMu.Lock()
	defer l.stateMu.Unlock()
	if l.state == shared.FamilyStopped {
		return nil
	}
	if l.ingress == nil {
		l.ingress = make(chan *IngressItem, ingressBufferOf(l.cfg))
		if l.state == shared.FamilyRunning {
			l.startInterfaceIngress()
		}
	}
	return l.ingress
}

func (l *CommLoop) startInterfaceIngress() {
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		l.loopInterfaceIngress()
	}()
}

// InChan
//
// Functional role (Brique DSL):
// - expose: communication family ingress channel for context emitter side
//
//
// Expected Message Fields:
// - none (function does not read message envelope fields directly).
//
// Expected Params Keys/values:
// - none (no `msg.Intention.Params[...]` key consumed directly in this function).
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
// - receiver `l *CommLoop`.
//
//
// Outputs:
// - returns CommLoop protected inbound channel (`chan junction.Delivery`)
//
//
// Contract:
// - Returns the same family ingress channel for the lifetime of the loop.

func (l *CommLoop) InChan() chan junction.Delivery { return l.in }

// State
//
// Functional role (Brique DSL):
// - read: current communication family lifecycle state
//
//
// Expected Message Fields:
// - none (function does not read message envelope fields directly).
//
// Expected Params Keys/values:
// - none (no `msg.Intention.Params[...]` key consumed directly in this function).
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
// - receiver `l *CommLoop`.
//
//
// Outputs:
// - returns current `shared.FamilyState`
//
//
// Contract:
// - Snapshot is lock-consistent at read time.

func (l *CommLoop) State() shared.FamilyState {
	l.stateMu.RLock()
	defer l.stateMu.RUnlock()
	return l.state
}

// Start
//
// Functional role (Brique DSL):
// - >sequence:
//   - validate lifecycle transition to running
//   - start core comm loops (context ingress, inter-context ingress, interface ingress)
//   - start each configured interface runtime (start + read/write goroutines)
//   - mark family as running
//   - register context ingress channel in global comm registry
//   - register declared wrapper boundaries
//
//
// Expected Message Fields:
// - none (function does not read message envelope fields directly).
//
// Expected Params Keys/values:
// - none (no `msg.Intention.Params[...]` key consumed directly in this function).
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
//   - traces may be emitted indirectly by downstream routing functions.
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - interface traffic and registry bindings are activated indirectly by this function.
// - On error:
//   - none.
//
// State/Storage Effects:
// - launches core Comm goroutines.
// - starts configured interface runtimes and their read/write loops.
// - advances synchronized per-interface lifecycle state during startup.
// - registers the context and wrapper boundaries in the global comm registry.
// - mutates lifecycle state to `shared.FamilyRunning`.
//
// Inputs:
// - receiver `l *CommLoop`.
//
//
// Outputs:
// - no direct return value; observable outputs are goroutine startup, interface activation, and registry registration side effects.
//
//
// Contract:
// - Idempotent for already running/stopped instance (no restart of stopped instance).
// - Best-effort interface startup: failed interfaces are marked failed and skipped.
// - Running means all resources required by the configured directions are acquired.
// - Any required loop exit before shutdown marks only that interface failed and closes it.
// - Already-running and already-stopped instances return without side effects.
// - Interface startup failures do not stop internal context routing or healthy interfaces.
// - Registry registration is skipped when `frame` or `frame.CtxCommReg` is nil.

func (l *CommLoop) Start() {
	l.stateMu.Lock()
	if l.state == shared.FamilyRunning {
		l.stateMu.Unlock()
		return
	}
	if l.state == shared.FamilyStopped {
		//no restart of family instance; create a new context instead.
		l.stateMu.Unlock()
		return
	}
	if l.signedExternalIngress != nil {
		if hub := l.signedTransportHub(); hub != nil && hub.SetIngress(l.receiveSignedTransport) == nil {
			l.signedTransportBound = true
		}
	}

	// Core loops:
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		l.loopContextIngress()
	}()

	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		l.loopInterContextIngress()
	}()

	if l.ingress != nil {
		l.startInterfaceIngress()
	}

	if l.interfaceOutcomes != nil {
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			l.loopInterfaceEgressOutcomes()
		}()
	}
	if l.signedExternalOutcomes != nil {
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			l.loopSignedExternalEgressOutcomes()
		}()
	}
	if l.signedExternalIngress != nil {
		workers := runtime.GOMAXPROCS(0)
		if workers < 1 {
			workers = 1
		}
		if workers > 16 {
			workers = 16
		}
		for range workers {
			l.wg.Add(1)
			go func() {
				defer l.wg.Done()
				l.loopSignedExternalIngress()
			}()
		}
	}
	if l.signedTransportEgress != nil {
		for range 4 {
			l.wg.Add(1)
			go func() {
				defer l.wg.Done()
				l.loopSignedTransportEgress()
			}()
		}
	}
	if l.signedExternalIngress != nil {
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			l.loopPendingExternalExpirations()
		}()
	}

	// Interfaces:
	// - Start() is blocking/non-long-lived: it prepares the interface (connect/bind/listen, etc.).
	// - ReadLoop/WriteLoop are long-lived goroutines.
	for _, rt := range l.ifaces {
		if rt == nil || rt.Impl == nil {
			continue
		}

		if err := rt.beginStart(); err != nil {
			rt.markFailed(err)
			l.sendToTrace(circulation.Message{}, circulation.ValueTraceCommReject, "interface_unavailable", fmt.Sprintf("interface %q cannot start: %v", rt.Name, err))
			continue
		}

		// Start acquires every resource required for readiness. Long-lived
		// transport work starts only after this synchronous boundary succeeds.
		err := rt.Impl.Start()
		if err != nil {
			rt.markFailed(err)
			_ = rt.closeImpl()
			l.sendToTrace(circulation.Message{}, circulation.ValueTraceCommReject, "interface_unavailable", fmt.Sprintf("interface %q start failed: %v", rt.Name, err))
			continue
		}
		if !rt.markRunning() {
			_ = rt.closeImpl()
			continue
		}

		directions := rt.Impl.Directions()
		if directions.ReadLoop {
			l.startInterfaceLoop(rt, "read", rt.Impl.ReadLoop)
		}
		if directions.WriteLoop {
			l.startInterfaceLoop(rt, "write", rt.Impl.WriteLoop)
		}
	}

	l.state = shared.FamilyRunning

	// Register ctxIn in the global registry so other contexts can address this context.
	if l.frame != nil && l.frame.CtxCommReg != nil {
		l.frame.CtxCommReg.Register(shared.ContextAddr(l.frame.CtxId), l.ctxIn, l.frame.CtxExtName)

		for _, iface := range l.cfg.Ifaces {
			rt := l.ifaces[iface.Name]
			if iface.Type == EndpointUI && iface.Name != "" && rt != nil && rt.isRunning() {
				l.frame.CtxCommReg.RegisterUI(iface.Name, shared.ContextAddr(l.frame.CtxId))
			}
		}

		for _, wrapperName := range l.cfg.WrapperBoundary {
			_ = l.frame.CtxCommReg.RegisterWrapperBoundary(wrapperName, shared.ContextAddr(l.frame.CtxId))
		}
		l.registerDiagnosers()
	}
	l.stateMu.Unlock()
}

func (l *CommLoop) startInterfaceLoop(rt *InterfaceRuntime, direction string, run func() error) {
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		err := run()
		select {
		case <-l.done:
			return
		default:
		}
		if err == nil {
			err = fmt.Errorf("interface %q %s loop exited unexpectedly", rt.Name, direction)
		} else {
			err = fmt.Errorf("interface %q %s loop failed: %w", rt.Name, direction, err)
		}
		if !rt.markFailed(err) {
			return
		}
		_ = rt.closeImpl()
		if rt.Type == EndpointUI && rt.Name != "" && l.frame != nil && l.frame.CtxCommReg != nil {
			l.frame.CtxCommReg.UnregisterUIOwner(rt.Name, shared.ContextAddr(l.frame.CtxId))
		}
		l.sendToTrace(circulation.Message{}, circulation.ValueTraceCommReject, "interface_unavailable", err.Error())
	}()
}

// Stop
//
// Functional role (Brique DSL):
// - >sequence:
//   - broadcast stop signal (`done`)
//   - close all interface runtimes (best effort)
//   - unregister context and wrapper boundaries from global registry
//   - wait for loops termination (bounded by safety timeout)
//   - mark family as stopped
//
//
// Expected Message Fields:
// - none (function does not read message envelope fields directly).
//
// Expected Params Keys/values:
// - none (no `msg.Intention.Params[...]` key consumed directly in this function).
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
//   - traces may be emitted indirectly by interface shutdown and routing teardown.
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
// - closes lifecycle `done` once.
// - closes all interface runtimes best effort.
// - unregisters the context and wrapper boundaries from the global registry.
// - clears pending external reply routes owned by this communication loop.
// - waits for loop goroutines up to 5 seconds before continuing shutdown completion.
// - mutates lifecycle state to `shared.FamilyStopped`.
//
// Inputs:
// - receiver `l *CommLoop`.
//
//
// Outputs:
// - no direct return value; observable outputs are interface close, registry cleanup, and lifecycle transition side effects.
//
//
// Contract:
// - Safe to call multiple times (`once` guard on stop signal).
// - Stops communication family instance without restart semantics.
// - Repeated calls may reattempt interface close and registry unregister even though the stop signal is emitted only once.
// - Marks the family stopped even if some goroutines fail to exit before the 5-second safety timeout.

func (l *CommLoop) Stop() {
	l.once.Do(func() {
		l.stateMu.Lock()
		l.state = shared.FamilyStopped
		l.stateMu.Unlock()
		if l.signedTransportBound {
			if hub := l.signedTransportHub(); hub != nil {
				_ = hub.SetIngress(nil)
			}
			l.signedTransportBound = false
		}
		l.drainPendingExternalState()
		close(l.done)
	})

	// Unregister ctxIn.
	if l.frame != nil && l.frame.CtxCommReg != nil {
		l.frame.CtxCommReg.Unregister(shared.ContextAddr(l.frame.CtxId), l.frame.CtxExtName)

		for _, iface := range l.cfg.Ifaces {
			if iface.Type == EndpointUI && iface.Name != "" {
				l.frame.CtxCommReg.UnregisterUIOwner(iface.Name, shared.ContextAddr(l.frame.CtxId))
			}
		}

		for _, wrapperName := range l.cfg.WrapperBoundary {
			l.frame.CtxCommReg.UnregisterWrapperBoundary(wrapperName)
		}
		l.unregisterDiagnosers()
	}

	// Ask all external interfaces to close after removing routing exposure.
	for _, rt := range l.ifaces {
		if rt == nil {
			continue
		}
		_ = rt.Close()
	}

	done := make(chan struct{})
	go func() { l.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		// safety: avoid deadlock if an interface loop does not exit after Close().
	}
}

// Suspend
//
// Functional role (Brique DSL):
// - no-op (placeholder for future suspension semantics)
//
//
// Expected Message Fields:
// - none (function does not read message envelope fields directly).
//
// Expected Params Keys/values:
// - none (no `msg.Intention.Params[...]` key consumed directly in this function).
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
// - receiver `l *CommLoop`.
//
//
// Outputs:
// - no direct return value and no side effects.
//
//
// Contract:
// - Intentionally unused in current lifecycle model.

func (l *CommLoop) Suspend() {
	// Not used.
}

// loopContextIngress
//
// Functional role (Brique DSL):
// - listen: family ingress channel (`in`)
// - for each message:
//   - route outbound via routeEgress
// - stop on done/closed channel
//
//
// Expected Message Fields:
// - message fields consumed indirectly via `routeEgress`:
//   - `kind`
//   - `to.context`
//   - `from.context`
//   - destination type envelope (via `msgType(&msg)`)
//
// Expected Params Keys/values:
// - none (no `msg.Intention.Params[...]` key consumed directly in this function).
//
// Produced Response Fields:
// - Valid:
//   - responses and intentions may be emitted indirectly by `routeEgress`.
// - On error:
//   - errors may be emitted indirectly by `routeEgress`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Trace:
// - Valid:
//   - comm egress trace plus any delegated drop/reject traces may be emitted indirectly by `routeEgress`.
// - On error:
//   - delegated drop/reject traces may be emitted indirectly by `routeEgress`.
//
// Produced Outbound Message:
// - Valid:
//   - routed outbound traffic may be relayed indirectly to contexts, root boundary, or interfaces via `routeEgress`.
// - On error:
//   - delegated trace messages may be emitted indirectly via `routeEgress`.
//
// State/Storage Effects:
// - reads from `l.in` until shutdown and delegates each message to egress routing.
//
// Inputs:
// - receiver `l *CommLoop`.
// - stream from `l.in`.
//
//
// Outputs:
// - no direct return value; observable outputs are delegated egress side effects.
//
//
// Contract:
// - Dedicated goroutine for context -> comm egress path.

func (l *CommLoop) loopContextIngress() {
	for {
		select {
		case <-l.done:
			return
		case delivery, ok := <-l.in:
			if !ok {
				return
			}
			msg, valid := delivery.Message()
			if !valid {
				continue
			}
			l.routeEgressSafely(msg, delivery)
		}
	}
}

// loopInterContextIngress
//
// Functional role (Brique DSL):
// - listen: inter-context ingress channel (`ctxIn`)
// - for each message:
//   - route inbound via routeIngress with endpoint=inner context
// - stop on done/closed channel
//
//
// Expected Message Fields:
// - message fields consumed indirectly via `routeIngress(msg, EndpointInnerCtx, "")`:
//   - `kind`
//   - `to.context`
//   - `to.type`
//   - `from.context`
//   - authenticated Delivery authority (never message identity fields)
//   - `intention.params`
//
// Expected Params Keys/values:
// - params keys consumed indirectly via root scatter branch:
//   - `circulation.KeyScatteredParam`
//
// Produced Response Fields:
// - Valid:
//   - responses and intentions may be emitted indirectly by `routeIngress`.
// - On error:
//   - errors may be emitted indirectly by `routeIngress`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Trace:
// - Valid:
//   - comm ingress traces plus any delegated reject traces may be emitted indirectly by `routeIngress`.
// - On error:
//   - delegated reject traces may be emitted indirectly by `routeIngress`.
//
// Produced Outbound Message:
// - Valid:
//   - admitted ingress traffic may be relayed indirectly to local control/family channels, contexts, or interfaces via `routeIngress`.
// - On error:
//   - delegated trace messages may be emitted indirectly via `routeIngress`.
//
// State/Storage Effects:
// - reads from `l.ctxIn` until shutdown and delegates each message to ingress routing.
//
// Inputs:
// - receiver `l *CommLoop`.
// - stream from `l.ctxIn`.
//
//
// Outputs:
// - no direct return value; observable outputs are delegated ingress side effects.
//
//
// Contract:
// - Dedicated goroutine for context-to-context inbound path.

func (l *CommLoop) loopInterContextIngress() {
	for {
		select {
		case <-l.done:
			return
		case delivery, ok := <-l.ctxIn:
			if !ok {
				return
			}
			msg, valid := delivery.Message()
			if !valid {
				continue
			}
			l.routeIngressSafely(msg, EndpointInnerCtx, delivery)
		}
	}
}

// loopInterfaceIngress
//
// Functional role (Brique DSL):
// - listen: global interface ingress channel (`ingress`)
// - for each ingress item:
//   - route inbound via routeIngress with provided endpoint/interface name
// - stop on done/closed channel
//
//
// Expected Message Fields:
// - message fields consumed indirectly via `routeIngress(it.Msg, it.Endpoint, it.IfaceName)`:
//   - `kind`
//   - `to.context`
//   - `to.type`
//   - `from.context`
//   - interface endpoint provenance; raw external messages are rejected
//   - `intention.params`
//
// Expected Params Keys/values:
// - params keys consumed indirectly via root scatter branch:
//   - `circulation.KeyScatteredParam`
//
// Produced Response Fields:
// - Valid:
//   - responses and intentions may be emitted indirectly by `routeIngress`.
// - On error:
//   - errors may be emitted indirectly by `routeIngress`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none directly from this function.
// - On error:
//   - none directly from this function.
//
// Produced Trace:
// - Valid:
//   - comm ingress traces plus any delegated reject traces may be emitted indirectly by `routeIngress`.
// - On error:
//   - delegated reject traces may be emitted indirectly by `routeIngress`.
//
// Produced Outbound Message:
// - Valid:
//   - admitted interface traffic may be relayed indirectly to local control/family channels, contexts, or interfaces via `routeIngress`.
// - On error:
//   - delegated trace messages may be emitted indirectly via `routeIngress`.
//
// State/Storage Effects:
// - reads from `l.ingress` until shutdown and delegates each ingress item to routing.
//
// Inputs:
// - receiver `l *CommLoop`.
// - stream from `l.ingress` (`IngressItem`).
//
//
// Outputs:
// - no direct return value; observable outputs are delegated ingress side effects.
//
//
// Contract:
// - Dedicated goroutine for interface -> comm inbound path.

func (l *CommLoop) loopInterfaceIngress() {
	for {
		select {
		case <-l.done:
			return
		case it, ok := <-l.ingress:
			if !ok {
				return
			}
			l.handleInterfaceIngressSafely(*it)
		}
	}
}

// handleInterfaceIngress admits and routes one item that arrived from an
// interface: a delegated wrapper call, a restricted wrapper's own intention, or
// an ordinary message.
func (l *CommLoop) handleInterfaceIngress(it IngressItem) {
	if it.Delivery.Valid() {
		message, valid := it.Delivery.Message()
		if !valid {
			return
		}
		l.routeIngress(message, it.Endpoint, it.IfaceName, it.Delivery)
		return
	}
	if it.WrapperDelegation.Valid() {
		if resolved, err := l.resolveWrapperDelegatedIngressDetailed(it); !resolved {
			detail := "wrapper delegation could not be resolved"
			if err != nil {
				detail += ": " + err.Error()
			}
			// The trace says what failed; the wrapper, which waits on a delegation it holds, is always answered, with
			// a reason, nothing of its call having run (review X3-05).
			l.sendToTrace(it.Msg, circulation.ValueTraceCommReject, "wrapper_delegation_refused", detail)
			switch {
			case errors.Is(err, junction.ErrDerivedCapabilityDenied):
				l.refuseDelegatedWrapperCall(it, refusal.CapabilityDenied(circulation.ValueOriginCommunication))
			case errors.Is(err, junction.ErrWrapperDelegationExpired) || errors.Is(err, junction.ErrWrapperDelegationExhausted) ||
				errors.Is(err, junction.ErrWrapperDelegationInvalid):
				// The handle the call came in on is no longer usable (its request was answered, it expired or it was used up).
				// Without an answer the wrapper would wait for its whole timeout for a response that never comes.
				l.refuseDelegatedWrapperCall(it, &circulation.ResponseProblem{
					Origin: circulation.ValueOriginCommunication, Code: circulation.ValueCodeUnavailable,
					Message: "wrapper delegation is no longer valid: it expired, was used up, or its request was answered",
					Details: circulation.ReasonDetails("delegation_ended", circulation.ValueOutcomeNotRun),
				})
			case errors.Is(err, junction.ErrChainBudget):
				// Not the canonical refusal: the wrapper is looping or fanning out, and it is told
				// so, since nothing about the capacity is being hidden from it.
				l.refuseDelegatedWrapperCall(it, &circulation.ResponseProblem{
					Origin: circulation.ValueOriginCommunication, Code: circulation.ValueCodeUnavailable,
					Message: "call chain budget exceeded",
					Details: circulation.ReasonDetails(audit.ReasonChainBudget, circulation.ValueOutcomeNotRun),
				})
			default:
				l.refuseDelegatedWrapperCall(it, &circulation.ResponseProblem{
					Origin: circulation.ValueOriginCommunication, Code: circulation.ValueCodeInternal,
					Message: "the delegated call could not be admitted",
					Details: circulation.ReasonDetails("internal", circulation.ValueOutcomeNotRun),
				})
			}
		}
		return
	}
	if delivery, restricted, err := l.restrictedWrapperDelivery(it); restricted {
		if err != nil {
			l.refuseRestrictedWrapper(it, err)
			return
		}
		message, _ := delivery.Message()
		l.routeIngress(message, it.Endpoint, it.IfaceName, delivery)
		return
	}
	l.routeIngress(it.Msg, it.Endpoint, it.IfaceName)
}
