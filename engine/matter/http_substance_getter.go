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

// matter/https_substance_getter.go
//
// SubstanceHTTP (data-plane) for brique-mode substance bytes.
//
// Goals:
// - Start/Stop an HTTP server as part of MatterLoop lifecycle.
// - Create read/write "leases" bound to (rid, tok, matter_id, rev, expiry).
// - Serve bytes from disk for READ leases.
// - Receive bytes to disk for WRITE leases (data-plane ONLY).
//   Finalization (atomic replace + metadata commit + catalog update) is delegated to
//   a control-plane function associated with matter.write.
// - Close lease when transfer completes (or expires).
// - Prevent TOCTOU by binding lease to rev.
//
// Non-goals:
// - Global auth / identity. Control-plane already authorized; data-plane checks only tok+expiry+binding.
// - Resumable uploads and multipart transfers.

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

const substancePathPrefix = "/substance/"
const healthzPath = "/healthz"

const defaultMaxUploadBytes = int64(256 << 20) // 256MB
const defaultUploadIdleTimeout = 15 * time.Second
const defaultUploadMaxDuration = 10 * time.Minute
const defaultMaxTransfers = 32
const defaultLeaseMaxLife = 10 * time.Minute
const defaultAuthorizationRecheck = 5 * time.Second
const defaultReadIdleTimeout = 15 * time.Second

const timeToLiveLease = 30 //30s
const sweeperPeriod = 1    //1s

// -----------------------------
// Public handle returned by matter.read / matter.write
// -----------------------------

type SubstanceHTTPHandle struct {
	Kind      string         `json:"kind"` // "http"
	BaseURL   string         `json:"base_url"`
	Path      string         `json:"path"` // "/substance/<rid>"
	RID       string         `json:"rid"`
	Tok       string         `json:"tok"`
	ExpiresAt int64          `json:"expires_at"` // unix_nano
	Rev       int64          `json:"revision"`   // lease rev binding
	NewBrique map[string]any `json:"new_brique"`
	SizeHint  int64          `json:"size_hint,omitempty"`
	Method    string         `json:"method"` // "GET" or "PUT"
}

// -----------------------------
// Internal lease model
// -----------------------------

type leaseMode string

const (
	leaseRead   leaseMode = "read"
	leaseWrite  leaseMode = "write"
	leaseAppend leaseMode = "append"
)

type lease struct {
	owner      *MatterLoop
	rid        string
	tok        string
	mode       leaseMode
	matter     string
	rev        int64
	newBrique  map[string]any
	expires    time.Time
	maxExpires time.Time

	// Control-plane provenance (best-effort) for notifications.
	srcIntentionID string

	// Disk binding (brique-mode only)
	ctxDir        string
	matterRoot    string
	substancePath string

	// For WRITE
	tmpSubstancePath string
	tmpMatterPath    string
	stagedMatter     []byte
	expectedSHA256   string
	uploading        bool // guarded by HTTPSubstanceGetter.mu
	uploadBody       io.Closer
	uploadDeadline   time.Time
	baseBytes        int64
	baseLines        int64
	framing          string
	readOffset       int64
	readLength       int64
	readRanged       bool
	readDelivered    []byteInterval

	// authz is set for a lease opened for an external caller; nil otherwise. It is
	// written once before the handle is returned and read on every use.
	authz *leaseAuthz
}

type byteInterval struct{ start, end int64 }

// expired
//
// Functional role (Brique DSL):
// - evaluate lease expiry against current time.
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
// - now time.Time.
//
//
// Outputs:
//
// - returns bool.
//
//
// Contract:
// - Returns `true` only when the lease has a non-zero expiry instant strictly before `now`.
//

func (s *lease) expired(now time.Time) bool {
	return !s.expires.IsZero() && now.After(s.expires)
}

// -----------------------------
// HTTPSubstanceGetter
// -----------------------------

type HTTPSubstanceGetter struct {
	ml      *MatterLoop
	ownerMu sync.Mutex
	owners  map[*MatterLoop]struct{}

	mu     sync.RWMutex
	leases map[string]*lease // rid -> lease

	// Server
	srvMu      sync.Mutex
	srv        *http.Server
	ln         net.Listener
	baseURL    string
	publicURL  string
	listenAddr string

	defaultTTL           time.Duration
	maxUploadBytes       int64
	uploadIdleTimeout    time.Duration
	uploadMaxDuration    time.Duration
	transferSlots        chan struct{}
	leaseMaxLife         time.Duration
	readIdleTimeout      time.Duration
	byteBudget           *ownerByteBudget
	heavyBudget          *ownerByteBudget
	authorizationRecheck time.Duration
	now                  func() time.Time
	authorizeLease       func(*lease) bool

	// sweeper lifecycle
	done  chan struct{}
	once  sync.Once
	wg    sync.WaitGroup
	sweep time.Duration
}

// NewHTTPSubstanceGetter
//
// Functional role (Brique DSL):
// - initialize HTTP substance getter state, lease registry, lifecycle channels, and default timing policy.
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
// - allocates lease registry, lifecycle channels, and timing configuration in memory.
//
// Inputs:
//
// - ml *MatterLoop.
//
//
// Outputs:
//
// - returns *HTTPSubstanceGetter.
//
//
// Contract:
// - Returns a stopped getter with empty lease state and no network side effects.
// - The getter reuses the provided `MatterLoop` pointer directly and does not validate it here.
//

func NewHTTPSubstanceGetter(ml *MatterLoop) *HTTPSubstanceGetter {
	return &HTTPSubstanceGetter{
		ml:                   ml,
		owners:               make(map[*MatterLoop]struct{}),
		leases:               make(map[string]*lease),
		defaultTTL:           timeToLiveLease * time.Second,
		maxUploadBytes:       defaultMaxUploadBytes,
		uploadIdleTimeout:    defaultUploadIdleTimeout,
		uploadMaxDuration:    defaultUploadMaxDuration,
		transferSlots:        make(chan struct{}, defaultMaxTransfers),
		leaseMaxLife:         defaultLeaseMaxLife,
		readIdleTimeout:      defaultReadIdleTimeout,
		authorizationRecheck: defaultAuthorizationRecheck,
		listenAddr:           "127.0.0.1:0",
		sweep:                sweeperPeriod * time.Second,
		done:                 make(chan struct{}),
	}
}

// Start starts the HTTP server (best-effort). Safe to call multiple times.
// Start
//
// Functional role (Brique DSL):
// - >sequence:
//   - no-op when HTTP server is already running
//   - bind localhost listener on ephemeral port
//   - install `/substance/` and `/healthz` handlers
//   - start HTTP serve loop and lease sweeper loop
//   - publish runtime base URL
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
//
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
//
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - none directly from this function.
//
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - none directly from this function.
//
// - On error:
//   - none.
//
// State/Storage Effects:
// - binds a localhost listener and starts HTTP server goroutines.
// - publishes the runtime base URL.
//
// Inputs:
//
// - none.
//
// Outputs:
//
// - returns error.
//
// Contract:
// - Idempotent while running; repeated calls return without rebinding a second server.
// - After a successful stop, the closed `done` channel is not recreated; restarting the sweeper is therefore not supported on the same instance.
func (g *HTTPSubstanceGetter) Start() error {
	g.srvMu.Lock()
	defer g.srvMu.Unlock()
	if g.srv != nil {
		return nil
	}

	listenAddr := strings.TrimSpace(g.listenAddr)
	if listenAddr == "" {
		listenAddr = "127.0.0.1:0"
	}
	publicURL, err := validateLeasePublicURL(g.publicURL)
	if err != nil {
		return err
	}
	if !isLoopbackListenAddress(listenAddr) && publicURL == "" {
		return errors.New("non-loopback lease_listen requires public_url")
	}
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc(substancePathPrefix, g.handleSubstance)
	if publicURL == "" {
		mux.HandleFunc(healthzPath, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	}

	srv := &http.Server{
		Handler:           leaseHTTPHeaders(mux),
		ReadHeaderTimeout: 5 * time.Second,
	}

	g.ln = ln
	g.srv = srv
	g.baseURL = publicURL
	if g.baseURL == "" {
		g.baseURL = "http://" + ln.Addr().String()
	}

	// Background accept loop.
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		_ = srv.Serve(ln)
	}()

	// Sweeper (expires leases + trace).
	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		g.sweeperLoop()
	}()

	return nil
}

// Acquire attaches one Matter family to the instance-wide data plane. The
// listener starts with the first owner and remains available until the last
// Context releases it.
func (g *HTTPSubstanceGetter) Acquire(owner *MatterLoop) error {
	if g == nil || owner == nil {
		return errors.New("matter data-plane owner is nil")
	}
	g.ownerMu.Lock()
	defer g.ownerMu.Unlock()
	if _, exists := g.owners[owner]; exists {
		return nil
	}
	if len(g.owners) == 0 {
		if err := g.Start(); err != nil {
			return err
		}
	}
	g.owners[owner] = struct{}{}
	return nil
}

// Release detaches a Context, invalidates only its bearer leases, and stops the
// shared listener only after the final Context has left.
func (g *HTTPSubstanceGetter) Release(owner *MatterLoop) error {
	if g == nil || owner == nil {
		return nil
	}
	g.ownerMu.Lock()
	if _, exists := g.owners[owner]; !exists {
		g.ownerMu.Unlock()
		return nil
	}
	delete(g.owners, owner)
	last := len(g.owners) == 0
	if last {
		g.closeMatterLoopLeases(owner)
		defer g.ownerMu.Unlock()
		return g.Stop()
	}
	g.ownerMu.Unlock()
	g.closeMatterLoopLeases(owner)
	return nil
}

func (g *HTTPSubstanceGetter) closeMatterLoopLeases(owner *MatterLoop) int {
	if g == nil || owner == nil {
		return 0
	}
	g.mu.RLock()
	rids := make([]string, 0)
	for rid, lz := range g.leases {
		if g.ownerOf(lz) == owner {
			rids = append(rids, rid)
		}
	}
	g.mu.RUnlock()
	for _, rid := range rids {
		g.closeLease(rid, "context_stopped")
	}
	return len(rids)
}

func validateLeasePublicURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("public_url must be an exact HTTPS base URL without credentials, query or fragment")
	}
	return parsed.String(), nil
}

func isLoopbackListenAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Stop stops the HTTP server and clears leases. Safe to call multiple times.
// Stop
//
// Functional role (Brique DSL):
// - >sequence:
//   - stop sweeper lifecycle
//   - detach current HTTP server and listener
//   - complete and clear all active leases
//   - shutdown server with timeout and wait for background goroutines to exit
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
//
// - On error:
//   - none.
//
// Produced Response Payload Keys/values:
// - Valid:
//   - none.
//
// - On error:
//   - none.
//
// Produced Trace:
// - Valid:
//   - trace fields may be emitted indirectly by `closeLease`.
//
// - On error:
//   - none.
//
// Produced Outbound Message:
// - Valid:
//   - kind, ts, and trace may be emitted indirectly for lease close/expire events.
//
// - On error:
//   - none.
//
// State/Storage Effects:
// - closes getter lifecycle once.
// - clears all active leases and completes them.
// - shuts down the HTTP server and listener.
//
// Inputs:
//
// - none.
//
// Outputs:
//
// - returns error.
//
// Contract:
// - Safe to call multiple times; all remaining leases are completed before return.
// - Active HTTP transfers are stopped before lease-owned temporary files are removed.
func (g *HTTPSubstanceGetter) Stop() error {
	// Stop sweeper
	g.once.Do(func() { close(g.done) })

	g.srvMu.Lock()
	srv := g.srv
	ln := g.ln
	g.srv = nil
	g.ln = nil
	g.baseURL = ""
	g.srvMu.Unlock()

	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := srv.Shutdown(ctx); err != nil {
			// Force active connections closed before deleting their lease files.
			_ = srv.Close()
		}
		cancel()
		if ln != nil {
			_ = ln.Close()
		}
	}

	// Wait for the server and sweeper before cleaning lease-owned files.
	g.wg.Wait()

	g.mu.Lock()
	for _, lz := range g.leases {
		if lz != nil && (lz.mode == leaseWrite || lz.mode == leaseAppend) {
			_ = os.Remove(lz.tmpSubstancePath)
			_ = os.Remove(lz.tmpMatterPath)
		}
	}
	g.leases = make(map[string]*lease)
	g.mu.Unlock()

	return nil
}

// BaseURL
//
// Functional role (Brique DSL):
// - read current HTTP getter base URL under server lock.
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
// - acquires and releases the server lock.
//
// Inputs:
//
// - none.
//
//
// Outputs:
//
// - returns string.
//
//
// Contract:
// - Returns empty string when the HTTP getter is not running.
// - Uses `srvMu` for synchronization even though it is a read-only query.
//

func (g *HTTPSubstanceGetter) BaseURL() string {
	g.srvMu.Lock()
	defer g.srvMu.Unlock()
	return g.baseURL
}

func (g *HTTPSubstanceGetter) currentTime() time.Time {
	if g != nil && g.now != nil {
		return g.now()
	}
	return time.Now()
}

func (g *HTTPSubstanceGetter) leaseTimes(ttl time.Duration) (time.Time, time.Time) {
	now := g.currentTime()
	maxLife := g.leaseMaxLife
	if maxLife <= 0 {
		maxLife = defaultLeaseMaxLife
	}
	maximum := now.Add(maxLife)
	expires := now.Add(ttl)
	if expires.After(maximum) {
		expires = maximum
	}
	return expires, maximum
}

func (g *HTTPSubstanceGetter) allowed(lz *lease) bool {
	if g != nil && g.authorizeLease != nil {
		return g.authorizeLease(lz)
	}
	return lz != nil && lz.authz.allowed(lz.matter)
}
