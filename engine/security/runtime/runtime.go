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

// Package runtime owns the complete immutable instance security runtime that
// may be published to routing. Construction alone activates no interface.
package runtime

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"brique_engine/engine/security/pending"
	"brique_engine/engine/security/replay"
	"brique_engine/engine/security/signer"
	"brique_engine/engine/security/trust"
)

var (
	identifierPattern    = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,63}$`)
	interfaceNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]{0,63}$`)
)

// Peer binds a principal to its audience. Network peers also have an adapter
// and either one target or several named endpoints. File-only peers have neither.
type Peer struct {
	PrincipalID        string               `json:"principal_id"`
	AudienceInstanceID string               `json:"audience_instance_id"`
	Interface          string               `json:"interface"`
	Target             string               `json:"target,omitempty"`
	Endpoints          []trust.PeerEndpoint `json:"endpoints,omitempty"`
}

// Machines are the places the peer is reached at. A peer with one target is one machine with no
// name, to which every key of the principal belongs (an empty KeyIDs).
func (peer Peer) Machines() []trust.PeerEndpoint {
	if len(peer.Endpoints) > 0 {
		return peer.Endpoints
	}
	if peer.Target == "" {
		return nil
	}
	return []trust.PeerEndpoint{{Target: peer.Target}}
}

// ForEndpoint resolves the audience and adapter of a selected machine.
func (peer Peer) ForEndpoint(endpoint trust.PeerEndpoint) Peer {
	if endpoint.AudienceInstanceID != "" {
		peer.AudienceInstanceID = endpoint.AudienceInstanceID
	}
	if endpoint.Interface != "" {
		peer.Interface = endpoint.Interface
	}
	return peer
}

func (peer Peer) validTransport() bool {
	if !validIdentifier(peer.PrincipalID) || !validIdentifier(peer.AudienceInstanceID) {
		return false
	}
	if peer.Interface == "" {
		return peer.Target == "" && len(peer.Endpoints) == 0
	}
	if !validInterfaceName(peer.Interface) {
		return false
	}
	if len(peer.Endpoints) == 0 {
		return validHTTPSBase(peer.Target)
	}
	if peer.Target != "" || len(peer.Endpoints) > trust.MaxPeerEndpoints {
		return false
	}
	names := make(map[string]struct{}, len(peer.Endpoints))
	for _, endpoint := range peer.Endpoints {
		route := peer.ForEndpoint(endpoint)
		if !validIdentifier(endpoint.Name) || !validHTTPSBase(endpoint.Target) || len(endpoint.KeyIDs) == 0 ||
			!validIdentifier(route.AudienceInstanceID) || !validInterfaceName(route.Interface) {
			return false
		}
		if _, duplicate := names[endpoint.Name]; duplicate {
			return false
		}
		names[endpoint.Name] = struct{}{}
	}
	return true
}

type PeerDirectory struct {
	byPrincipal map[string]Peer
	byAudience  map[string]string
}

func NewPeerDirectory(peers []Peer) (*PeerDirectory, error) {
	if peers == nil || len(peers) > 1024 {
		return nil, fmt.Errorf("external peer inventory must be present and bounded")
	}
	directory := &PeerDirectory{byPrincipal: make(map[string]Peer, len(peers)), byAudience: make(map[string]string, len(peers))}
	for _, peer := range peers {
		if !peer.validTransport() {
			return nil, fmt.Errorf("invalid external peer")
		}
		if _, duplicate := directory.byPrincipal[peer.PrincipalID]; duplicate {
			return nil, fmt.Errorf("duplicate external peer principal")
		}
		machines := peer.Machines()
		if len(machines) == 0 {
			machines = []trust.PeerEndpoint{{}}
		}
		for _, machine := range machines {
			audience := peer.ForEndpoint(machine).AudienceInstanceID
			if owner, duplicate := directory.byAudience[audience]; duplicate && owner != peer.PrincipalID {
				return nil, fmt.Errorf("external audience is bound to multiple principals")
			}
			directory.byAudience[audience] = peer.PrincipalID
		}
		directory.byPrincipal[peer.PrincipalID] = peer
	}
	return directory, nil
}

func validInterfaceName(value string) bool {
	return interfaceNamePattern.MatchString(value)
}

func (directory *PeerDirectory) Lookup(principalID string) (Peer, bool) {
	if directory == nil {
		return Peer{}, false
	}
	peer, exists := directory.byPrincipal[principalID]
	return peer, exists
}

func (directory *PeerDirectory) Peers() []Peer {
	if directory == nil {
		return nil
	}
	result := make([]Peer, 0, len(directory.byPrincipal))
	for _, peer := range directory.byPrincipal {
		result = append(result, peer)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].PrincipalID < result[j].PrincipalID })
	return result
}

type Runtime struct {
	instanceID string
	signers    *signer.Set
	trust      *trust.Runtime
	peers      *PeerDirectory
	replay     replay.Coordinator
	pending    *pending.Registry
	closeOnce  sync.Once
	closeErr   error
}

func New(instanceID string, signers *signer.Set, trustRuntime *trust.Runtime, peers *PeerDirectory, replayCoordinator replay.Coordinator, pendingResponses *pending.Registry) (*Runtime, error) {
	if !validIdentifier(instanceID) || signers == nil || signers.Active() == nil || trustRuntime == nil || trustRuntime.InstanceID() != instanceID || peers == nil || replayCoordinator == nil || pendingResponses == nil {
		return nil, fmt.Errorf("complete security runtime is required")
	}
	return &Runtime{instanceID: instanceID, signers: signers, trust: trustRuntime, peers: peers, replay: replayCoordinator, pending: pendingResponses}, nil
}

func (runtime *Runtime) InstanceID() string                 { return runtime.instanceID }
func (runtime *Runtime) Signers() *signer.Set               { return runtime.signers }
func (runtime *Runtime) Trust() *trust.Runtime              { return runtime.trust }
func (runtime *Runtime) Peer(principal string) (Peer, bool) { return runtime.peers.Lookup(principal) }
func (runtime *Runtime) Replay() replay.Coordinator         { return runtime.replay }
func (runtime *Runtime) Pending() *pending.Registry         { return runtime.pending }

// Destination is where one message to a principal goes: the machine, and the key the message is
// sealed to.
type Destination struct {
	Peer     Peer
	Endpoint trust.PeerEndpoint
	Key      trust.PrincipalKey
}

// Destination resolves a message to a principal. With a name it is that machine; without one it
// is the machine of the principal's most recent key. The key is the most recent one of the
// machine that is valid at the given time, and a key that starts later is never chosen.
func (runtime *Runtime) Destination(principalID, machine string, at time.Time) (Destination, error) {
	peer, found := runtime.peers.Lookup(principalID)
	snapshot := runtime.trust.Active()
	if !found || peer.Interface == "" || snapshot == nil {
		return Destination{}, fmt.Errorf("external peer is not configured")
	}
	keys := snapshot.ActiveKeys(principalID, at)
	for _, key := range keys { // most recent first: the first key that lives on a machine decides
		for _, endpoint := range peer.Machines() {
			if machine != "" && endpoint.Name != machine {
				continue
			}
			if livesOn(endpoint, key.KeyID) {
				return Destination{Peer: peer.ForEndpoint(endpoint), Endpoint: endpoint, Key: key}, nil
			}
		}
	}
	return Destination{}, fmt.Errorf("external peer has no usable key there")
}

// FileDestination resolves a recipient without requiring a network endpoint.
func (runtime *Runtime) FileDestination(principalID string, at time.Time) (Destination, error) {
	peer, found := runtime.peers.Lookup(principalID)
	snapshot := runtime.trust.Active()
	if !found || snapshot == nil {
		return Destination{}, fmt.Errorf("external peer is not configured")
	}
	if peer.Interface != "" {
		return runtime.Destination(principalID, "", at)
	}
	keys := snapshot.ActiveKeys(principalID, at)
	if len(keys) == 0 {
		return Destination{}, fmt.Errorf("external peer has no usable key")
	}
	return Destination{Peer: peer, Key: keys[0]}, nil
}

// DestinationOfKey is the machine a key lives on, for the answer to a message that key signed.
func (runtime *Runtime) DestinationOfKey(principalID, keyID string) (Peer, trust.PeerEndpoint, bool) {
	peer, found := runtime.peers.Lookup(principalID)
	if !found || peer.Interface == "" {
		return Peer{}, trust.PeerEndpoint{}, false
	}
	for _, endpoint := range peer.Machines() {
		if livesOn(endpoint, keyID) {
			return peer.ForEndpoint(endpoint), endpoint, true
		}
	}
	return Peer{}, trust.PeerEndpoint{}, false
}

// livesOn says whether a key belongs to a machine; a machine with no key list takes them all.
func livesOn(endpoint trust.PeerEndpoint, keyID string) bool {
	if len(endpoint.KeyIDs) == 0 {
		return true
	}
	for _, id := range endpoint.KeyIDs {
		if id == keyID {
			return true
		}
	}
	return false
}

func (runtime *Runtime) Close() error {
	if runtime == nil {
		return nil
	}
	runtime.closeOnce.Do(func() {
		if runtime.replay != nil {
			runtime.closeErr = runtime.replay.Close()
		}
		if err := runtime.signers.Close(); runtime.closeErr == nil {
			runtime.closeErr = err
		}
	})
	return runtime.closeErr
}

func validIdentifier(value string) bool { return identifierPattern.MatchString(value) }

func validHTTPSBase(value string) bool {
	if strings.TrimSpace(value) != value || value == "" {
		return false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return false
	}
	return parsed.Path == "" || strings.HasPrefix(parsed.Path, "/")
}
