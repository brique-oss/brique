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

package matter

// matter/matter_loop.go
//
// Matter family: authoritative persistence + strict runtime catalog + atomic commit.
//
// Design-aligned contract (see Matter design doc):
// - MatterLoop.InChan receives Intentions and Responses (from Comm).
// - Each incoming intention is handled in a job goroutine (loop never blocks).
// - Catalog strictness (v1): operations rely on the in-memory catalog.
//   vNext optimization (implemented here): the catalog becomes a cache populated lazily on first access (per-id).
//   Descriptor JSON (matter.json / structure json) is loaded from disk only when the addressed entity is requested.
// - Filesystem layout:
//   <context_dir>/
//     matter/     (matter instances)
//     structure/  (structure instances)
//     schema/     (schemas, reflexive only; not cataloged)
//   Catalog file (WIP): <context_dir>/mat_struct_cfg.json
// - Atomic commit (double rename):
//   1) payload (data.bin.tmp -> data.bin) if written
//   2) metadata (matter.json<tmpSuffix> -> matter.json)
//   3) rewrite mat_struct_cfg.json under catalogMu
//
// MatterLoop performs local filesystem IO, but never routes intentions itself.
// All egress (responses/events) is emitted through Comm.
//
// NOTE: Capability implementations live in separate files in the same package.
// This file defines the loop, lifecycle, dispatch table, and shared helpers.

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"brique_engine/engine/circulation"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/engine/security/access"
	"brique_engine/engine/shared"
)

// -----------------------------
// Defaults
// -----------------------------

const defaultPendingTimeout = 30 * time.Second

// defaultMaxHandlers bounds the Matter operations running at once; past it the loop answers "busy" at once. It was 64, which a few dozen
// active continuities reach (each operation of a pilot is several). Setting: engine_config.matter.max_handlers.
const defaultMaxHandlers = 512
const defaultInlineMaxBytes int64 = 256 << 10

const matterDirName = "matter"
const structureDirName = "structure"
const tmpSuffix = ".tmp"

const matterDescriptorSuffix = ".matter.json"

// -----------------------------
// Runtime catalog projection
// -----------------------------

// CatalogEntry is the strict runtime projection persisted to mat_struct_cfg.json and held in memory.
// keeps it intentionally generic (maps) to avoid enforcing schema-level semantics in engine.
type CatalogEntry struct {
	Brique map[string]any `json:"brique"`
}

// shallowCopyMapAny
//
// Functional role (Brique DSL):
// - shallow-copy one `map[string]any` for catalog or document projection reuse.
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
// - allocates one new top-level map when input is non-nil.
//
// Inputs:
//
// - in map[string]any.
//
//
// Outputs:
//
// - returns map[string]any.
//
//
// Contract:
// - Nested maps and slices remain shared; only the top-level map is copied.
//

func shallowCopyMapAny(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// revNow
//
// Functional role (Brique DSL):
// - generate revision timestamp for successful Matter or Structure commits.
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
// - receiver `l *MatterLoop`.
//
//
// Outputs:
//
// - returns int64.
//
//
// Contract:
// - Returns current Unix nanoseconds; callers persist it into `brique.rev` and runtime catalog entries.

func revNow() int64 { return time.Now().UnixNano() }

// nextRevision returns a revision that is strictly greater than current, even
// when the wall clock has not advanced or has moved backwards.
func nextRevision(current int64) (int64, error) {
	if current == math.MaxInt64 {
		return 0, fmt.Errorf("revision exhausted at max int64")
	}
	rev := revNow()
	if rev <= current {
		return current + 1, nil
	}
	return rev, nil
}

// setBriqueRev
//
// Functional role (Brique DSL):
// - ensure document has `brique` section and assign revision value into `brique.rev`.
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
// - mutates `doc[circulation.KeyBrique][circulation.KeyRevision]` when `doc` is non-nil.
//
// Inputs:
//
// - doc map[string]any, rev int64.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Nil document is ignored.
//

func setBriqueRev(doc map[string]any, rev int64) {
	if doc == nil {
		return
	}
	syn, _ := doc[circulation.KeyBrique].(map[string]any)
	if syn == nil {
		syn = map[string]any{}
		doc[circulation.KeyBrique] = syn
	}
	syn[circulation.KeyRevision] = rev
}

// -----------------------------
// Capability dispatch
// -----------------------------

type capHandler func(*MatterLoop, circulation.Message)

// buildCapTable
//
// Functional role (Brique DSL):
// - build static capability dispatch table for MatterLoop handlers.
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
// - allocates and returns a new static dispatch map.
//
// Inputs:
// - receiver `l *MatterLoop`.
//
//
// Outputs:
//
// - returns map[string]capHandler.
//
//
// Contract:
// - Returned map binds capability names to methods without runtime mutation.
//

// canonicalCapTable is read-only after construction. Method expressions bind
// each call to the receiving Loop rather than storing Context state here.
var canonicalCapTable = buildCapTable()

func buildCapTable() map[string]capHandler {
	return map[string]capHandler{
		// lifecycle
		"matter.create":    (*MatterLoop).capMatterCreate,
		"matter.delete":    (*MatterLoop).capMatterDelete,
		"matter.clone":     (*MatterLoop).capMatterClone,
		"matter.derive":    (*MatterLoop).capMatterDerive,
		"structure.create": (*MatterLoop).capStructureCreate,
		"structure.delete": (*MatterLoop).capStructureDelete,
		"structure.clone":  (*MatterLoop).capStructureClone,
		"structure.derive": (*MatterLoop).capStructureDerive,

		// read & introspection
		"matter.read":       (*MatterLoop).capMatterRead,
		"matter.stat":       (*MatterLoop).capMatterStat,
		"matter.exists":     (*MatterLoop).capMatterExists,
		"matter.read_batch": (*MatterLoop).capMatterReadBatch,
		"structure.read":    (*MatterLoop).capStructureRead,

		// write
		"matter.write":    (*MatterLoop).capMatterWrite,
		"matter.append":   (*MatterLoop).capMatterAppend,
		"matter.truncate": (*MatterLoop).capMatterTruncate,
		"structure.patch": (*MatterLoop).capStructurePatch,

		// subscriptions
		"matter.subscribe":        (*MatterLoop).capMatterSubscribe,
		"matter.unsubscribe":      (*MatterLoop).capMatterUnsubscribe,
		"matter.subscription.ack": (*MatterLoop).capMatterSubscriptionAck,
	}
}

// -----------------------------
// MatterLoop (junction.FamilyLoop)
// -----------------------------

type MatterLoop struct {
	frame          *junction.ContextRegistry
	deliveryIn     chan junction.Delivery
	inlineMaxBytes int64

	// quarantined holds the Matters whose transaction journal could not be recovered at start, with the cause: their
	// calls are answered unavailable while the rest of the family runs (D-02). Written by Start only.
	quarantined map[string]string

	// minFreeDiskBytes is the free-space floor under which every mutation is refused (0 disables).
	minFreeDiskBytes int64

	// outboxTTL is the age after which an undelivered durable event is dropped (0 keeps them forever).
	outboxTTL time.Duration

	// static dispatch
	caps           map[string]capHandler
	accessRegistry *access.Registry

	// bounded handler admission (inbox never blocks)
	handlerSlots chan struct{}

	// runtime catalogs (strict, decoupled)
	matterCatalogMu  sync.RWMutex
	structCatalogMu  sync.RWMutex
	catalogMatter    map[string]CatalogEntry
	catalogStructure map[string]CatalogEntry

	// per-item load locks, held only while someone uses them (D-10)
	lockMu sync.Mutex
	locks  map[string]*itemLock

	// subscriptions (brique-mode only)
	subsMu   sync.RWMutex
	subs     map[string]map[string]MatterSubscription // matter_id -> sub_id -> subscription
	outboxMu sync.Mutex
	outbox   []MatterPendingEvent
	// outboxNextSeq is the position the next event file will take; outboxManifested is true once
	// the /3 manifest is on disk. Both are guarded by outboxMu.
	outboxNextSeq    int64
	outboxManifested bool
	// eventStoreMu serializes snapshots and durable publication across Matters;
	// otherwise a slower writer could publish an older snapshot after a newer one.
	eventStoreMu sync.Mutex
	markerMu     sync.Mutex

	maintenance        *MatterMaintenance
	ownsMaintenance    bool
	maintenanceReady   atomic.Bool
	maintenanceStopped <-chan struct{}

	// substance http (data-plane)
	subHTTP *HTTPSubstanceGetter

	// pending maps IntentionID -> response channel for awaiting jobs (cross-context reads, structure resolution, etc.)
	pMu     sync.RWMutex
	pending map[string]chan circulation.Message

	// externalRequests binds an executing admitted root request to response
	// construction. Entries exist only for the synchronous admitted handler lifetime.
	externalRequestMu sync.RWMutex
	// deliveryPathCheck replaces the peer-directory lookup in tests.
	deliveryPathCheck func(principalID string) bool
	externalRequests  map[string]junction.Delivery

	// lifecycle
	stateMu sync.RWMutex
	state   shared.FamilyState
	done    chan struct{}
	once    sync.Once
	wg      sync.WaitGroup
}

// NewMatterLoop
//
// Functional role (Brique DSL):
// - initialize MatterLoop state, dispatch table, catalogs, locks, pending registry, and data-plane getter.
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
// - allocates MatterLoop runtime state, channels, maps, and HTTP substance getter instance.
//
// Inputs:
//
// - frame *junction.ContextRegistry.
//
//
// Outputs:
//
// - returns *MatterLoop.
//
//
// Contract:
// - Returns a stopped loop ready for `Start`, with empty caches and registries.
// - The HTTP substance getter is constructed eagerly and bound to this loop instance, but not started here.
//

// maxHandlersOf: the configured number of simultaneous Matter operations, or the default.
func maxHandlersOf(cfg map[string]any) int {
	if value := shared.AnyToInt64(cfg[configuration.KeyMatterMaxHandlers]); value > 0 {
		return int(value)
	}
	return defaultMaxHandlers
}

// NewMatterLoopWithSharedServices connects the two independent Matter services
// owned by the instance. Standalone family Loops own their maintenance service.
func NewMatterLoopWithSharedServices(frame *junction.ContextRegistry, cfg map[string]any, sharedHTTP *HTTPSubstanceGetter, maintenance *MatterMaintenance) *MatterLoop {
	ownsMaintenance := maintenance == nil
	if maintenance == nil {
		maintenance = NewMatterMaintenance()
	}
	l := &MatterLoop{
		frame:          frame,
		deliveryIn:     make(chan junction.Delivery, 16),
		inlineMaxBytes: defaultInlineMaxBytes,

		caps:            canonicalCapTable,
		accessRegistry:  AccessRegistry(),
		maintenance:     maintenance,
		ownsMaintenance: ownsMaintenance,

		handlerSlots: make(chan struct{}, maxHandlersOf(cfg)),

		catalogMatter:    make(map[string]CatalogEntry),
		catalogStructure: make(map[string]CatalogEntry),
		locks:            make(map[string]*itemLock),

		subs: make(map[string]map[string]MatterSubscription),

		pending: make(map[string]chan circulation.Message),

		externalRequests: make(map[string]junction.Delivery),

		state: shared.FamilyInitializing,
		done:  make(chan struct{}),
	}

	l.subHTTP = sharedHTTP
	if l.subHTTP == nil {
		l.subHTTP = NewHTTPSubstanceGetter(l)
	}
	if value := shared.AnyToInt64(cfg[configuration.KeyMatterInlineMaxBytes]); value > 0 {
		l.inlineMaxBytes = value
	}
	l.outboxTTL = defaultOutboxTTL
	if raw, present := cfg[configuration.KeyMatterOutboxTTLHours]; present {
		if value := shared.AnyToInt64(raw); value >= 0 {
			l.outboxTTL = time.Duration(value) * time.Hour
		}
	}
	l.minFreeDiskBytes = defaultMinFreeDiskBytes
	if raw, present := cfg[configuration.KeyMatterMinFreeDiskMiB]; present {
		if value := shared.AnyToInt64(raw); value >= 0 {
			l.minFreeDiskBytes = value << 20
		}
	}
	if sharedHTTP == nil {
		// Root only: the whole instance writes its Matters one way (review decision C, matter_durability.go).
		durable, _ := cfg[configuration.KeyMatterDurableWrites].(bool)
		setDurableWrites(durable)
		if value := shared.AnyToInt64(cfg[configuration.KeyMatterMaxUploadBytes]); value > 0 {
			l.subHTTP.maxUploadBytes = value
		}
		if value := shared.AnyToInt64(cfg[configuration.KeyMatterLeaseTTLms]); value > 0 {
			l.subHTTP.defaultTTL = time.Duration(value) * time.Millisecond
		}
		if value, ok := cfg[configuration.KeyMatterPublicURL].(string); ok {
			l.subHTTP.publicURL = strings.TrimSpace(value)
		}
		if value, ok := cfg[configuration.KeyMatterLeaseListen].(string); ok && strings.TrimSpace(value) != "" {
			l.subHTTP.listenAddr = strings.TrimSpace(value)
		}
		if value := shared.AnyToInt64(cfg[configuration.KeyMatterMaxTransfers]); value > 0 {
			l.subHTTP.transferSlots = make(chan struct{}, int(value))
		}
		if value := shared.AnyToInt64(cfg[configuration.KeyMatterLeaseMaxLifeMS]); value > 0 {
			l.subHTTP.leaseMaxLife = time.Duration(value) * time.Millisecond
		}
		if value := shared.AnyToInt64(cfg[configuration.KeyMatterReadIdleMS]); value > 0 {
			l.subHTTP.readIdleTimeout = time.Duration(value) * time.Millisecond
		}
		burst, perMinute := defaultOwnerBytesBurst, defaultOwnerBytesPerMinute
		if raw, present := cfg[configuration.KeyMatterOwnerBytesBurstMiB]; present {
			if value := shared.AnyToInt64(raw); value >= 0 {
				burst = value << 20
			}
		}
		if raw, present := cfg[configuration.KeyMatterOwnerBytesPerMinuteMiB]; present {
			if value := shared.AnyToInt64(raw); value >= 0 {
				perMinute = value << 20
			}
		}
		l.subHTTP.byteBudget = newOwnerByteBudget(burst, perMinute)
		heavyPerSecond, heavyBurst := defaultHeavyPerSecond, defaultHeavyBurst
		if raw, present := cfg[configuration.KeyMatterHeavyPerSecond]; present {
			if value := shared.AnyToInt64(raw); value >= 0 {
				heavyPerSecond = value
			}
		}
		if raw, present := cfg[configuration.KeyMatterHeavyBurst]; present {
			if value := shared.AnyToInt64(raw); value >= 0 {
				heavyBurst = value
			}
		}
		l.subHTTP.heavyBudget = newOwnerByteBudget(heavyBurst, heavyPerSecond*60)
	}

	return l
}

func (l *MatterLoop) SubstanceHTTP() *HTTPSubstanceGetter {
	if l == nil {
		return nil
	}
	return l.subHTTP
}

// InChan
//
// Functional role (Brique DSL):
// - expose MatterLoop inbox channel used by junction and Comm.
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
// - receiver `l *MatterLoop`.
//
//
// Outputs:
//
// - returns the protected family boundary (`chan junction.Delivery`).
//
//
// Contract:
// - Returns the same protected boundary channel for the lifetime of the loop.
//

func (l *MatterLoop) InChan() chan junction.Delivery { return l.deliveryIn }

// State
//
// Functional role (Brique DSL):
// - read MatterLoop lifecycle state under shared lock.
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
// - receiver `l *MatterLoop`.
//
//
// Outputs:
//
// - returns shared.FamilyState.
//
//
// Contract:
// - Snapshot is lock-consistent at read time.
//

func (l *MatterLoop) State() shared.FamilyState {
	l.stateMu.RLock()
	defer l.stateMu.RUnlock()
	return l.state
}

// Start
//
// Functional role (Brique DSL):
// - >sequence:
//   - no-op when already running or permanently stopped
//   - start substance HTTP getter best-effort
//   - start inbox loop goroutine
//   - switch family state to running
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
// - may start the HTTP substance getter.
// - launches the inbox goroutine once per successful start.
// - mutates family lifecycle state to `shared.FamilyRunning`.
//
// Inputs:
// - receiver `l *MatterLoop`.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Once state reaches `FamilyStopped`, restart is refused.
// - Already-running instances are left unchanged.
// - HTTP substance getter startup is best effort; a start failure does not prevent the loop from entering `FamilyRunning`.
//

func (l *MatterLoop) Start() {
	l.stateMu.Lock()
	if l.state == shared.FamilyRunning {
		l.stateMu.Unlock()
		return
	}
	if l.state == shared.FamilyStopped {
		//no restart
		l.stateMu.Unlock()
		return
	}
	if l.frame != nil && strings.TrimSpace(l.frame.ContextDir) != "" {
		matterRoot := filepath.Join(l.frame.ContextDir, matterDirName)
		// Fail closed, one Matter at a time: no handler or data-plane transfer may observe a partially committed
		// Matter. A journal that cannot be recovered quarantines its Matter, and stays as evidence: the Matter is
		// available again once the journal is repaired and the context restarted.
		failed, err := recoverMatterTransactionsEach(matterRoot)
		if err != nil {
			l.refuseEverything("its transaction journals are unreadable", err)
			return
		}
		if len(failed) != 0 {
			l.quarantined = make(map[string]string, len(failed))
			for matterID, cause := range failed {
				l.quarantined[matterID] = cause.Error()
				fmt.Fprintf(os.Stderr, "Matter %s of %s is quarantined: its transaction journal cannot be recovered: %v\n", matterID, l.frame.CtxId, cause)
			}
		}
		removeMatterTemporaries(matterRoot, l.quarantined)
		if err := l.loadMatterEventState(); err != nil {
			l.refuseEverything("its event state cannot be loaded", err)
			return
		}
		if _, err := l.reconcileMatterEventMarkers(true); err != nil {
			l.refuseEverything("its event markers cannot be reconciled", err)
			return
		}
	}

	// Start Substance HTTP (best-effort)
	if l.subHTTP != nil {
		_ = l.subHTTP.Acquire(l)
	}

	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		l.loopInbox()
	}()
	l.state = shared.FamilyRunning
	l.maintenanceReady.Store(true)
	l.outboxMu.Lock()
	hasOutbox := len(l.outbox) != 0
	l.outboxMu.Unlock()
	if hasOutbox {
		l.requestMaintenance(false)
	}
	l.stateMu.Unlock()
}

// refuseEverything leaves the family stopped when its whole state cannot be recovered, and says so: it logs the
// cause, and its entry keeps a reader that answers every call unavailable, instead of a channel nobody reads, which
// would fill and then hold the communication of the whole context (D-02). The caller holds stateMu.
func (l *MatterLoop) refuseEverything(what string, cause error) {
	l.state = shared.FamilyStopped
	l.stateMu.Unlock()
	reason := fmt.Sprintf("the Matter family of %s is stopped: %s", l.frame.CtxId, what)
	fmt.Fprintf(os.Stderr, "%s: %v\n", reason, cause)
	l.wg.Add(1)
	go func() {
		defer l.wg.Done()
		for {
			select {
			case <-l.done:
				return
			case delivery, ok := <-l.deliveryIn:
				if !ok {
					return
				}
				msg, valid := delivery.Message()
				if !valid || msg.Kind != circulation.ValueKindIntention {
					continue
				}
				if _, external := delivery.ExternalAdmission(); external {
					l.emitExternalMatterError(delivery, circulation.ValueCodeUnavailable, reason)
					continue
				}
				l.emitResponseError(errorResp(msg.Intention, circulation.ValueCodeUnavailable,
					circulation.ReasonDetails(circulation.ValueReasonMatterFamilyStopped, circulation.ValueOutcomeNotRun), reason))
			}
		}
	}()
}

// quarantineCause tells whether a call targets a quarantined Matter, and why.
func (l *MatterLoop) quarantineCause(in circulation.Intention) (string, bool) {
	if len(l.quarantined) == 0 || in.Params == nil {
		return "", false
	}
	matterID, _ := in.Params[circulation.KeyMatterID].(string)
	cause, quarantined := l.quarantined[matterID]
	return cause, quarantined
}

// Stop
//
// Functional role (Brique DSL):
// - >sequence:
//   - close lifecycle done channel once
//   - abandon all pending waits
//   - stop substance HTTP getter best-effort
//   - wait bounded time for worker goroutines to exit
//   - mark family state as stopped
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
// - closes the lifecycle `done` channel once.
// - clears pending wait registrations.
// - may stop the HTTP substance getter.
// - waits for worker goroutines with a bounded timeout.
// - mutates family lifecycle state to `shared.FamilyStopped`.
//
// Inputs:
// - receiver `l *MatterLoop`.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Stop is idempotent through `once`; wait is bounded to 5 seconds.
// - Repeated calls can still re-run pending abandonment and best-effort HTTP getter stop after the lifecycle signal has already been closed.
// - The family is marked stopped even if some worker goroutines remain blocked past the timeout.
//

func (l *MatterLoop) Stop() {
	l.once.Do(func() {
		l.stateMu.Lock()
		l.state = shared.FamilyStopped
		close(l.done)
		l.stateMu.Unlock()
		l.maintenanceStopped = l.maintenance.unregister(l)
	})

	// abandon all pending waits
	l.abandonAllPending()

	// Stop Substance HTTP (best-effort)
	if l.subHTTP != nil {
		_ = l.subHTTP.Release(l)
	}

	done := make(chan struct{})
	go func() {
		l.wg.Wait()
		if l.maintenanceStopped != nil {
			<-l.maintenanceStopped
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		// safety: avoid deadlock
	}

	if l.ownsMaintenance {
		l.maintenance.Stop()
	}
}

func (l *MatterLoop) requestMaintenance(markers bool) {
	if l.maintenanceReady.Load() {
		l.maintenance.request(l, markers)
	}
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
//
// - none.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - No state change is applied.
//

func (l *MatterLoop) Suspend() {
	// Not used.
}

// loopInbox
//
// Functional role (Brique DSL):
// - >sequence:
//   - read inbox until done or channel close
//   - branch on message kind:
//     - `intention` -> admit bounded handler goroutine, trace enter/exit, run job, or emit busy response when saturated
//     - `response` -> trace pending response and dispatch it to awaiting channel
//     - other kinds -> ignore
//
//
// Expected Message Fields:
// - message fields consumed directly or indirectly:
//   - `kind`
//   - `intention`
//   - `intention.from`
//   - `intention.intentionid`
//   - `intention.to`
//   - `response`
//   - `response.intentionid`
// - intention/response fields consumed indirectly via `sendToTrace` / `runJob` / `dispatchResponse` / `errorResp`:
//   - `intention.correlation.parent_intention_id`
//   - `intention.correlation.root_intention_id`
//
// Expected Params Keys/values:
// - none.
//
// Produced Response Fields:
// - Valid:
//   - response fields may be emitted indirectly via `runJob`.
// - On error:
//   - response.intentionid via `errorResp` in saturation branch or through `runJob`.
//   - response.to via `errorResp` in saturation branch or through `runJob`.
//   - response.from via `errorResp` in saturation branch or through `runJob`.
//   - response.status via `errorResp` in saturation branch or through `runJob`.
//   - response.error.origin via `errorResp` in saturation branch or through `runJob`.
//   - response.error.code via `errorResp` in saturation branch or through `runJob`.
//   - response.error.message via `errorResp` in saturation branch or through `runJob`.
//   - response.error.details via `errorResp` in saturation branch or through `runJob`.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none directly from this function.
// - On error:
//   - `circulation.KeyReason` in busy saturation responses.
//
// Produced Trace:
// - Valid:
//   - emits family-enter and family-exit traces around accepted intentions.
//   - emits pending-response traces for inbound responses handled by the loop.
// - On error:
//   - emits family-error traces for busy rejections and orphan-response traces for unmatched responses.
//
// Produced Outbound Message:
// - Valid:
//   - may emit capability responses, notifications, delegated requests, and trace messages through the dispatched handlers.
// - On error:
//   - emits a busy error response plus the associated trace traffic.
//
// State/Storage Effects:
// - launches bounded handler goroutines.
// - reads from inbox channel until shutdown.
// - writes to pending response channels indirectly via `dispatchResponse`.
//
// Inputs:
//
// - none.
//
//
// Outputs:
//
// - no direct return value; effects are produced via state updates, emitted messages, or filesystem I/O.
//
//
// Contract:
// - Inbox never blocks on handler execution; concurrency is bounded by `handlerSlots`.
//

func (l *MatterLoop) loopInbox() {
	for {
		select {
		case <-l.done:
			return
		case delivery, ok := <-l.deliveryIn:
			if !ok {
				return
			}
			l.handleInboxDelivery(delivery)
		}
	}
}

func matterCorrelationIDs(in circulation.Intention) (parentID, rootID string) {
	if in.Correlation == nil {
		return "", ""
	}
	return in.Correlation.ParentIntentionID, in.Correlation.RootIntentionID
}

func (l *MatterLoop) handleInboxDelivery(delivery junction.Delivery) {
	msg, valid := delivery.Message()
	if !valid {
		return
	}
	if _, external := delivery.ExternalAdmission(); external {
		intentionID, parentID, rootID := "", "", ""
		if msg.Kind == circulation.ValueKindIntention {
			intentionID = msg.Intention.IntentionID
			parentID, rootID = matterCorrelationIDs(msg.Intention)
		} else if msg.Kind == circulation.ValueKindResponse {
			intentionID = msg.Response.IntentionID
		}
		if err := l.authorizeExternalMatter(delivery); err != nil {
			l.sendToTrace(msg.Kind, intentionID, parentID, rootID, circulation.ValueTraceFamilyError)
			l.refuseExternalMatter(delivery, err)
			return
		}
		cleanup, err := l.bindExternalRequest(delivery)
		if err != nil {
			l.sendToTrace(msg.Kind, intentionID, parentID, rootID, circulation.ValueTraceFamilyError)
			l.emitExternalMatterError(delivery, circulation.ValueCodeUnavailable, err.Error())
			return
		}
		l.handleInboxMessageWithCompletion(msg, cleanup)
		return
	}
	l.handleInboxMessage(msg)
}

func (l *MatterLoop) handleInboxMessage(msg circulation.Message) {
	l.handleInboxMessageWithCompletion(msg, nil)
}

func (l *MatterLoop) handleInboxMessageWithCompletion(msg circulation.Message, completion func()) {
	switch msg.Kind {
	case circulation.ValueKindIntention:
		// Spawn job: inbox never blocks, but admission is bounded.
		select {
		case l.handlerSlots <- struct{}{}:
			l.wg.Add(1)
			go func(m circulation.Message) {
				defer l.wg.Done()
				defer func() { <-l.handlerSlots }()
				if completion != nil {
					defer completion()
				}
				// Declared after completion so that it runs first: the error answer
				// must leave while the request is still bound. A panic of one
				// operation is answered as an internal error; the engine carries on.
				// The job still ends with FamilyExit (EC-7).
				parentID, rootID := matterCorrelationIDs(m.Intention)
				defer shared.Recover(func(text string) {
					l.traceResponseError(m.Intention.IntentionID, circulation.ValueCodeInternal, text)
					l.emitResponseError(errorResp(m.Intention, circulation.ValueCodeInternal,
						map[string]any{circulation.KeyReason: "handler_panic"}, "internal error"))
					l.sendToTrace(circulation.ValueKindIntention, m.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilyExit)
				})
				l.sendToTrace(circulation.ValueKindIntention, m.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilyEnter)
				l.runJob(m)
				l.sendToTrace(circulation.ValueKindIntention, m.Intention.IntentionID, parentID, rootID, circulation.ValueTraceFamilyExit)
			}(msg)
		default:
			// Saturated: emit a saturation trace then fail-close with a busy error.
			in := msg.Intention
			parentID, rootID := matterCorrelationIDs(in)
			l.sendToTrace(circulation.ValueKindIntention, in.IntentionID, parentID, rootID, circulation.ValueTraceFamilySaturated)
			l.answerBusy(errorResp(
				in,
				circulation.ValueCodeUnavailable,
				circulation.BusyDetails(),
				"matter loop busy",
			), completion)
		}
	case circulation.ValueKindResponse:
		l.sendToTrace(circulation.ValueKindResponse, msg.Response.IntentionID, "", "", circulation.ValueTracePendingResponse)
		l.dispatchResponse(msg)
	default:
		if completion != nil {
			completion()
		}
	}
}
