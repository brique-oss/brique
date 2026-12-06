// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"time"

	"brique_engine/engine/security/policysrc"
	securityruntime "brique_engine/engine/security/runtime"
	"brique_engine/engine/security/secadmin"
	"brique_engine/engine/security/trust"
)

type securityOverview struct {
	InstanceID   string                  `json:"instance_id"`
	Principals   []overviewPrincipal     `json:"principals"`
	Peers        []securityruntime.Peer  `json:"peers"`
	Secrets      []overviewSecret        `json:"secrets"`
	WrapperFiles []secadmin.WrapperFiles `json:"wrapper_files"`
	Protected    []string                `json:"protected"`
}

type overviewPrincipal struct {
	ID         string                `json:"id"`
	Kind       string                `json:"kind"`
	Disabled   bool                  `json:"disabled"`
	Encryption string                `json:"encryption"`
	Sealed     bool                  `json:"sealed"`
	Limits     *policysrc.Limits     `json:"limits,omitempty"`
	Keys       []overviewKey         `json:"keys"`
	Grants     []overviewGrant       `json:"grants"`
	Actors     []overviewActor       `json:"actors"`
	Peer       *securityruntime.Peer `json:"peer,omitempty"`
}

type overviewKey struct {
	policysrc.Key
	KeyID string `json:"key_id"`
}

type overviewActor struct {
	ID     string          `json:"id"`
	Grants []overviewGrant `json:"grants"`
}

type overviewGrant struct {
	Rank    int      `json:"rank"`
	Verb    string   `json:"verb"`
	Targets []string `json:"targets"`
	Except  []string `json:"except,omitempty"`
	AsOwner string   `json:"as_owner,omitempty"`
}

type overviewSecret struct {
	Name     string   `json:"name"`
	Stored   bool     `json:"stored"`
	Size     int64    `json:"size,omitempty"`
	Modified string   `json:"modified,omitempty"`
	Wrappers []string `json:"wrappers"`
}

func overviewGrants(grants []policysrc.Grant) []overviewGrant {
	out := make([]overviewGrant, 0, len(grants))
	for index, grant := range grants {
		verb, targets, ok := grant.Verb()
		if !ok {
			continue
		}
		out = append(out, overviewGrant{Rank: index + 1, Verb: verb, Targets: targets,
			Except: append([]string(nil), grant.Except...), AsOwner: grant.AsOwner})
	}
	return out
}

func overviewCommand(dir *secadmin.Dir, args []string, global options, stdout io.Writer, fail func(string, ...any) int) int {
	if len(args) != 0 {
		return fail("usage: overview [--json]")
	}
	source, err := dir.LoadSource()
	if err != nil {
		return fail("%v", err)
	}
	peers := make([]securityruntime.Peer, 0, len(source.Peers))
	for _, peer := range source.Peers {
		peers = append(peers, securityruntime.Peer(peer))
	}
	sort.Slice(peers, func(i, j int) bool { return peers[i].PrincipalID < peers[j].PrincipalID })
	peerByPrincipal := make(map[string]*securityruntime.Peer, len(peers))
	for index := range peers {
		peerByPrincipal[peers[index].PrincipalID] = &peers[index]
	}
	ids := make([]string, 0, len(source.Principals))
	for id := range source.Principals {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	principals := make([]overviewPrincipal, 0, len(ids))
	for _, id := range ids {
		principal := source.Principals[id]
		encryption := principal.Encryption
		if encryption == "" {
			encryption = "default"
		}
		item := overviewPrincipal{ID: id, Kind: principal.Kind, Disabled: principal.Disabled,
			Encryption: encryption, Sealed: principal.Sealed(), Limits: principal.Limits,
			Keys: make([]overviewKey, 0, len(principal.Keys)), Grants: overviewGrants(principal.Grants),
			Actors: []overviewActor{}, Peer: peerByPrincipal[id]}
		for _, key := range principal.Keys {
			raw, err := base64.RawURLEncoding.DecodeString(key.PublicKey)
			if err != nil {
				return fail("invalid public key for %s: %v", id, err)
			}
			keyID, err := trust.SigningKeyID(ed25519.PublicKey(raw))
			if err != nil {
				return fail("invalid public key for %s: %v", id, err)
			}
			item.Keys = append(item.Keys, overviewKey{Key: key, KeyID: keyID})
		}
		actorIDs := make([]string, 0, len(principal.Actors))
		for actorID := range principal.Actors {
			actorIDs = append(actorIDs, actorID)
		}
		sort.Strings(actorIDs)
		for _, actorID := range actorIDs {
			item.Actors = append(item.Actors, overviewActor{ID: actorID, Grants: overviewGrants(principal.Actors[actorID].Grants)})
		}
		principals = append(principals, item)
	}
	stored, err := dir.SecretList()
	if err != nil {
		return fail("%v", err)
	}
	secretNames := map[string]bool{}
	storedByName := make(map[string]secadmin.SecretInfo, len(stored))
	for _, secret := range stored {
		secretNames[secret.Name], storedByName[secret.Name] = true, secret
	}
	for name := range source.Secrets {
		secretNames[name] = true
	}
	names := make([]string, 0, len(secretNames))
	for name := range secretNames {
		names = append(names, name)
	}
	sort.Strings(names)
	secrets := make([]overviewSecret, 0, len(names))
	for _, name := range names {
		info, exists := storedByName[name]
		wrappers := []string{}
		if grant := source.Secrets[name]; grant != nil {
			wrappers = append(wrappers, grant.Wrappers...)
			sort.Strings(wrappers)
		}
		item := overviewSecret{Name: name, Stored: exists, Wrappers: wrappers}
		if exists {
			item.Size, item.Modified = info.Size, info.ModTime.UTC().Format(time.RFC3339)
		}
		secrets = append(secrets, item)
	}
	files, err := dir.WrapperFileInventory()
	if err != nil {
		return fail("%v", err)
	}
	overview := securityOverview{InstanceID: source.InstanceID, Principals: principals,
		Peers: append([]securityruntime.Peer{}, peers...), Secrets: secrets, WrapperFiles: files,
		Protected: append([]string{}, source.Protected...)}
	if !global.has("json") {
		fmt.Fprintf(stdout, "%d principal(s), %d peer(s), %d secret(s), %d protected target(s).\n",
			len(principals), len(peers), len(secrets), len(overview.Protected))
		return 0
	}
	if err := json.NewEncoder(stdout).Encode(overview); err != nil {
		return fail("%v", err)
	}
	return 0
}
