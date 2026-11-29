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

package policysrc

import (
	"encoding/json"
	"strings"
	"testing"

	"brique_engine/engine/security/trust"
)

// The send right of a local principal (SECURITY.md §3.11, D07).

func send(targets ...string) Grant { return Grant{Send: TargetList(targets)} }

func sendSource(t *testing.T, wrapperGrants ...Grant) (*Source, map[string]testKey) {
	t.Helper()
	alice, bob := newTestKey(t), newTestKey(t)
	return &Source{Format: Format, Version: Version, InstanceID: "inst", PolicyID: "main", Principals: map[string]*Principal{
		"alice":         {Kind: "instance", Keys: []Key{{PublicKey: alice.public}}, Grants: []Grant{read("/root/**")}},
		"bob":           {Kind: "instance", Keys: []Key{{PublicKey: bob.public}}},
		"local.pilot":   {Kind: "local", Grants: append([]Grant{call("/root/**")}, wrapperGrants...)},
		"local.another": {Kind: "local", Grants: []Grant{call("/root/**")}},
	}}, map[string]testKey{"alice": alice, "bob": bob}
}

func TestSendCompilesToFormat5OnlyWhenUsed(t *testing.T) {
	plain, _ := sendSource(t)
	result, err := Compile(plain, testCatalog(), Options{Revision: "1", IssuedAt: "2026-10-24T12:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Policy.FormatVersion != trust.PolicyFormatVersionV2 {
		t.Fatalf("a source without send is format %s, want 2 so older engines keep reading it", result.Policy.FormatVersion)
	}
	granted, keys := sendSource(t, send("@ext_alice"), send("@ext_alice", "@ext_bob"))
	result, err = Compile(granted, testCatalog(), Options{Revision: "1", IssuedAt: "2026-10-24T12:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Policy.FormatVersion != trust.PolicyFormatVersionV5 {
		t.Fatalf("format = %s, want 5", result.Policy.FormatVersion)
	}
	for _, principal := range result.Policy.Principals {
		want := map[string]string{"local.pilot": "alice,bob"}[principal.PrincipalID]
		if got := strings.Join(principal.Send, ","); got != want {
			t.Fatalf("%s send = %q, want %q (sorted, once each)", principal.PrincipalID, got, want)
		}
	}

	c := compileToSnapshot(t, granted, keys)
	pilot, other := c.admissions["local.pilot"], c.admissions["local.another"]
	for _, check := range []struct {
		admission trust.Admission
		peer      string
		want      bool
	}{
		{pilot, "alice", true}, {pilot, "bob", true}, {pilot, "carol", false},
		{other, "alice", false},               // another local principal holds nothing
		{c.admissions["alice"], "bob", false}, // an instance never sends: no relay
	} {
		if got := c.snapshot.AuthorizeSend(check.admission, check.peer); got != check.want {
			t.Errorf("AuthorizeSend(%s) = %v, want %v", check.peer, got, check.want)
		}
	}
	if decision, _ := SendDecision(granted, "local.pilot", "@ext_bob"); !decision.Allowed || decision.Rank != 3 {
		t.Fatalf("SendDecision = %+v, want allowed by right no. 3", decision)
	}
	if decision, _ := SendDecision(granted, "local.another", "@ext_alice"); decision.Allowed {
		t.Fatalf("a principal without send is refused: %+v", decision)
	}
	if decision, _ := SendDecision(granted, "alice", "@ext_bob"); decision.Allowed || !strings.Contains(decision.Reason, "local") {
		t.Fatalf("an instance never holds send: %+v", decision)
	}
	if _, err := SendDecision(granted, "local.pilot", "/root/x"); err == nil {
		t.Fatal("a path is not a peer")
	}
}

func TestSendIsValidatedAgainstTheWholeSource(t *testing.T) {
	for name, mutate := range map[string]func(*Source){
		"an instance holds send": func(src *Source) {
			src.Principals["alice"].Grants = append(src.Principals["alice"].Grants, send("@ext_bob"))
		},
		"an unknown peer": func(src *Source) { src.Principals["local.pilot"].Grants = []Grant{send("@ext_carol")} },
		"a local peer":    func(src *Source) { src.Principals["local.pilot"].Grants = []Grant{send("@ext_local.another")} },
		"a machine":       func(src *Source) { src.Principals["local.pilot"].Grants = []Grant{send("@ext_alice~desk")} },
		"a path":          func(src *Source) { src.Principals["local.pilot"].Grants = []Grant{send("@ext_alice:/root/x")} },
		"a wildcard":      func(src *Source) { src.Principals["local.pilot"].Grants = []Grant{send("@ext_*")} },
		"twice":           func(src *Source) { src.Principals["local.pilot"].Grants = []Grant{send("@ext_alice", "@ext_alice")} },
		"with except": func(src *Source) {
			src.Principals["local.pilot"].Grants = []Grant{{Send: TargetList{"@ext_alice"}, Except: []string{"@ext_bob"}}}
		},
		"with as_owner": func(src *Source) {
			src.Principals["local.pilot"].Grants = []Grant{{Send: TargetList{"@ext_alice"}, AsOwner: "local.another"}}
		},
		"two verbs": func(src *Source) {
			src.Principals["local.pilot"].Grants = []Grant{{Send: TargetList{"@ext_alice"}, Read: TargetList{"/root/**"}}}
		},
		"an actor": func(src *Source) {
			src.Principals["alice"].Actors = map[string]*Actor{"ui": {Grants: []Grant{send("@ext_bob")}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			src, _ := sendSource(t)
			mutate(src)
			if err := Validate(src); err == nil {
				t.Fatalf("%s: the source must be invalid", name)
			}
		})
	}
}

func TestAPolicyWithSendBelowFormat5IsRefusedByTheEngine(t *testing.T) {
	granted, _ := sendSource(t, send("@ext_alice"))
	result, err := Compile(granted, testCatalog(), Options{Revision: "1", IssuedAt: "2026-10-24T12:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	result.Policy.FormatVersion = trust.PolicyFormatVersionV3
	raw, err := json.Marshal(result.Policy)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := trust.CanonicalPolicy(raw); err == nil || !strings.Contains(err.Error(), "send requires format version 5") {
		t.Fatalf("a policy that grants send below format 5 must be refused, got %v", err)
	}
}
