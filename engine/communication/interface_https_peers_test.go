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
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// A peer that does not answer delays only the messages to itself: a message to a healthy peer on the same interface
// leaves at once instead of queueing behind it (review B-03).
func TestAMutePeerDoesNotDelayAHealthyPeerOnTheSameInterface(t *testing.T) {
	release := make(chan struct{})
	mute := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer mute.Close()
	defer close(release)
	healthy := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) }))
	defer healthy.Close()

	machine := t.TempDir()
	if err := os.MkdirAll(filepath.Join(machine, "tls"), 0o700); err != nil {
		t.Fatal(err)
	}
	var trusted []byte
	for _, server := range []*httptest.Server{mute, healthy} {
		trusted = append(trusted, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})...)
	}
	if err := os.WriteFile(filepath.Join(machine, "tls", "trusted.pem"), trusted, 0o600); err != nil {
		t.Fatal(err)
	}
	rt, err := newHTTPSInterfaceRuntimeIn(InterfaceCfg{Name: "outerCtx", Type: "outerCtx", Driver: "https", Config: map[string]any{
		"egress_enabled": true, "path": "/brique"}}, machine)
	if err != nil {
		t.Fatal(err)
	}
	h := rt.Impl.(*HttpsInterface)
	defer h.Close()
	var mu sync.Mutex
	arrived := map[string]time.Time{}
	rt.SignedExternalEgress = make(chan signedExternalEgressItem, 8)
	rt.ReportSignedExternalOutcome = func(item signedExternalEgressItem, outcome InterfaceEgressOutcome) {
		mu.Lock()
		defer mu.Unlock()
		if _, seen := arrived[item.Key]; !seen {
			arrived[item.Key] = time.Now()
		}
	}
	go func() { _ = h.WriteLoop() }()

	started := time.Now()
	for _, item := range []signedExternalEgressItem{
		{Key: "mute-1", Endpoint: mute.URL, Envelope: []byte("{}")},
		{Key: "mute-2", Endpoint: mute.URL, Envelope: []byte("{}")},
		{Key: "healthy", Endpoint: healthy.URL, Envelope: []byte("{}")},
	} {
		rt.SignedExternalEgress <- item
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		at, done := arrived["healthy"]
		mu.Unlock()
		if done {
			if waited := at.Sub(started); waited > time.Second {
				t.Fatalf("the healthy peer was reached after %v, behind the mute one", waited)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the healthy peer was not reached within 3 s")
}
