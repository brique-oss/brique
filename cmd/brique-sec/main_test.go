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

package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"brique_engine/engine/security/audit"
	"brique_engine/engine/security/secadmin"
)

func sec(t *testing.T, dir string, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(append([]string{"--dir", dir}, args...), &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestOverviewConnectsPrincipalsPeersSecretsAndWrapperFiles(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	public, _, _ := ed25519.GenerateKey(nil)
	key := base64.RawURLEncoding.EncodeToString(public)
	mustOK(t, dir, "init", "--instance", "home")
	mustOK(t, dir, "principal", "add", "remote", "--kind", "instance", "--key", key)
	mustOK(t, dir, "principal", "key", "describe", "remote", key, "--description", "Laptop")
	mustOK(t, dir, "grant", "add", "remote", "read", "/root/catalog/**")
	mustOK(t, dir, "peer", "add", "remote", "--audience", "away")
	mustOK(t, dir, "secret", "allow", "anthropic", "llm")
	mustOK(t, dir, "protect", "add", "/root/admin/**")
	config := filepath.Join(t.TempDir(), "provider.json")
	if err := os.WriteFile(config, []byte(`{"provider":"anthropic"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mustOK(t, dir, "wrapper-file", "install", "llm", "provider.json", config)

	var overview securityOverview
	if err := json.Unmarshal([]byte(mustOK(t, dir, "overview", "--json")), &overview); err != nil {
		t.Fatal(err)
	}
	if overview.InstanceID != "home" || len(overview.Principals) != 1 || overview.Principals[0].Peer == nil ||
		len(overview.Principals[0].Grants) != 1 || overview.Principals[0].Grants[0].Verb != "read" {
		t.Fatalf("principal overview: %+v", overview)
	}
	if keys := overview.Principals[0].Keys; len(keys) != 1 || keys[0].Description != "Laptop" || !strings.HasPrefix(keys[0].KeyID, "bk1_") {
		t.Fatalf("key descriptions and IDs missing from overview: %+v", keys)
	}
	if len(overview.Secrets) != 1 || overview.Secrets[0].Name != "anthropic" || overview.Secrets[0].Stored ||
		strings.Join(overview.Secrets[0].Wrappers, ",") != "llm" {
		t.Fatalf("secret overview: %+v", overview.Secrets)
	}
	if len(overview.WrapperFiles) != 1 || overview.WrapperFiles[0].Wrapper != "llm" ||
		strings.Join(overview.WrapperFiles[0].Files, ",") != "provider.json" || len(overview.Protected) != 1 {
		t.Fatalf("files/protection overview: %+v %+v", overview.WrapperFiles, overview.Protected)
	}
}

func mustOK(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, errOut, code := sec(t, dir, args...)
	if code != 0 {
		t.Fatalf("brique-sec %v failed (%d): %s%s", args, code, out, errOut)
	}
	return out
}

// The acceptance criterion of phase 2: a catalog reader in three commands.
func TestCatalogReaderInThreeCommands(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	public, _, _ := ed25519.GenerateKey(nil)
	key := base64.RawURLEncoding.EncodeToString(public)

	mustOK(t, dir, "init", "--instance", "prod-a")
	mustOK(t, dir, "principal", "add", "partner-a", "--kind", "instance", "--key", key)
	mustOK(t, dir, "grant", "add", "partner-a", "read", "/root/catalog/**", "--except", "/root/catalog/secrets/**")
	out := mustOK(t, dir, "apply")
	if !strings.Contains(out, "Generation g000002 installed") {
		t.Fatalf("apply output:\n%s", out)
	}
	if out := mustOK(t, dir, "simulate", "partner-a", "read", "/root/catalog/a/matter/M"); !strings.HasPrefix(out, "ALLOWED") {
		t.Fatalf("simulate allowed:\n%s", out)
	}
	if out := mustOK(t, dir, "simulate", "partner-a", "read", "/root/catalog/secrets#matter:m"); !strings.HasPrefix(out, "DENIED") || !strings.Contains(out, "exception") {
		t.Fatalf("simulate excepted:\n%s", out)
	}
	if out := mustOK(t, dir, "simulate", "partner-a", "write", "/root/catalog#matter:m"); !strings.HasPrefix(out, "DENIED") || !strings.Contains(out, "no right") {
		t.Fatalf("simulate uncovered:\n%s", out)
	}
	if out := mustOK(t, dir, "grant", "list", "partner-a"); !strings.Contains(out, "1. read /root/catalog/** ") || !strings.Contains(out, "sauf /root/catalog/secrets/**") {
		t.Fatalf("grant list:\n%s", out)
	}
	if out := mustOK(t, dir, "principal", "list"); !strings.Contains(out, "partner-a") {
		t.Fatalf("principal list:\n%s", out)
	}
	if out := mustOK(t, dir, "apply"); !strings.Contains(out, "No change") {
		t.Fatalf("second apply:\n%s", out)
	}
	if out := mustOK(t, dir, "diff"); !strings.Contains(out, "No difference") {
		t.Fatalf("diff:\n%s", out)
	}
	if out := mustOK(t, dir, "doctor"); strings.Contains(out, "error:") {
		t.Fatalf("doctor:\n%s", out)
	}
}

func TestApplyRequiresTheReviewedSourceWhenADigestIsProvided(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	mustOK(t, dir, "init", "--instance", "review-test")
	mustOK(t, dir, "principal", "add", "local.reader", "--kind", "local")
	reviewed := strings.TrimSpace(mustOK(t, dir, "source", "digest"))
	mustOK(t, dir, "grant", "add", "local.reader", "read", "/root/**")
	if _, stderr, code := sec(t, dir, "apply", "--if-source", reviewed); code == 0 || !strings.Contains(stderr, "changed since it was reviewed") {
		t.Fatalf("applying a stale review: code=%d stderr=%s", code, stderr)
	}
	current := strings.TrimSpace(mustOK(t, dir, "source", "digest"))
	if out := mustOK(t, dir, "apply", "--if-source", current); !strings.Contains(out, "Generation g000002 installed") {
		t.Fatalf("applying the reviewed source: %s", out)
	}
}

func TestPublicWebRightsAreConfiguredWithoutAnAccountOrKey(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	mustOK(t, dir, "init", "--instance", "prod-a")
	mustOK(t, dir, "principal", "add", "public.web", "--kind", "public")
	mustOK(t, dir, "grant", "add", "public.web", "read", "/root/public/**")
	if out := mustOK(t, dir, "apply"); !strings.Contains(out, "Generation g000002 installed") {
		t.Fatalf("apply public policy:\n%s", out)
	}
	if out := mustOK(t, dir, "simulate", "public.web", "read", "/root/public/a#matter:m"); !strings.HasPrefix(out, "ALLOWED") {
		t.Fatalf("public read simulation:\n%s", out)
	}
	if _, stderr, code := sec(t, dir, "principal", "add", "visitors", "--kind", "public"); code == 0 || !strings.Contains(stderr, "public.web") {
		t.Fatalf("non-reserved public principal = code %d, stderr %q", code, stderr)
	}
}

func TestReservedBrowserActorNeedsAnExplicitGrant(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	public, _, _ := ed25519.GenerateKey(nil)
	mustOK(t, dir, "init", "--instance", "prod-a")
	mustOK(t, dir, "principal", "add", "peer-a", "--kind", "service", "--key", base64.RawURLEncoding.EncodeToString(public))
	mustOK(t, dir, "grant", "add", "peer-a", "read", "/root/public/**")
	if out := mustOK(t, dir, "simulate", "peer-a", "read", "/root/public/a#matter:m", "--actor", "brique.ui"); !strings.HasPrefix(out, "DENIED") || !strings.Contains(out, "declared") {
		t.Fatalf("unbound browser actor:\n%s", out)
	}
	mustOK(t, dir, "grant", "add", "peer-a", "read", "/root/public/ui/**", "--actor", "brique.ui")
	if out := mustOK(t, dir, "simulate", "peer-a", "read", "/root/public/ui/a#matter:m", "--actor", "brique.ui"); !strings.HasPrefix(out, "ALLOWED") {
		t.Fatalf("bound browser actor:\n%s", out)
	}
	if out := mustOK(t, dir, "simulate", "peer-a", "read", "/root/public/other#matter:m", "--actor", "brique.ui"); !strings.HasPrefix(out, "DENIED") {
		t.Fatalf("browser actor escaped its binding:\n%s", out)
	}
}

func TestLocalUIAuthorityIsConfiguredAsAKeylessLocalPrincipal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	mustOK(t, dir, "init", "--instance", "prod-a")
	mustOK(t, dir, "principal", "add", "local.ui", "--kind", "local")
	mustOK(t, dir, "grant", "add", "local.ui", "read", "/root/local-ui/**")
	if out := mustOK(t, dir, "apply"); !strings.Contains(out, "Generation g000002 installed") {
		t.Fatalf("apply local UI policy:\n%s", out)
	}
	if out := mustOK(t, dir, "simulate", "local.ui", "read", "/root/local-ui/a#matter:m"); !strings.HasPrefix(out, "ALLOWED") {
		t.Fatalf("local UI simulation:\n%s", out)
	}
}

func TestStrictFlowThroughTheCommandLine(t *testing.T) {
	work := t.TempDir()
	dir := filepath.Join(work, "security")
	authorityPublic, authorityPrivate, _ := ed25519.GenerateKey(nil)
	pemBytes, err := secadmin.PKCS8PEM(authorityPrivate)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(work, "authority.pem")
	if err := os.WriteFile(keyFile, pemBytes, 0o400); err != nil {
		t.Fatal(err)
	}
	mustOK(t, dir, "init", "--strict", "--instance", "prod-a", "--authority-public", base64.RawURLEncoding.EncodeToString(authorityPublic))
	unsigned, signed := filepath.Join(work, "unsigned.json"), filepath.Join(work, "signed.json")
	mustOK(t, dir, "compile", "--out", unsigned)
	mustOK(t, dir, "sign", "--key", keyFile, "--in", unsigned, "--out", signed)
	if out := mustOK(t, dir, "apply", "--signed", signed); !strings.Contains(out, "g000001") {
		t.Fatalf("signed apply:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, secadmin.AuthorityKeyFile)); err == nil {
		t.Fatal("strict mode left an authority key in the security directory")
	}
	// Applying the same signed policy again changes nothing...
	if out := mustOK(t, dir, "apply", "--signed", signed); !strings.Contains(out, "No change") {
		t.Fatalf("repeated signed apply:\n%s", out)
	}
	// ...and a stale signed policy is refused once the source has moved on.
	public, _, _ := ed25519.GenerateKey(nil)
	mustOK(t, dir, "principal", "add", "p", "--kind", "service", "--key", base64.RawURLEncoding.EncodeToString(public))
	if _, _, code := sec(t, dir, "apply", "--signed", signed); code == 0 {
		t.Fatal("a stale signed policy was installed")
	}
}

func TestUsageErrors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	mustOK(t, dir, "init", "--instance", "prod-a")
	for name, args := range map[string][]string{
		"unknown command":     {"frobnicate"},
		"unknown option":      {"apply", "--reloas"},
		"missing value":       {"principal", "add", "p", "--kind"},
		"grant needs target":  {"grant", "add", "p", "read"},
		"bad rank":            {"grant", "remove", "p", "x"},
		"simulate needs args": {"simulate", "p"},
		"init twice":          {"init", "--instance", "prod-a"},
	} {
		if _, _, code := sec(t, dir, args...); code == 0 {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, _, code := run0(); code != 2 {
		t.Errorf("no argument exit code = %d, want 2", code)
	}
	if _, _, code := sec(t, ""); code == 0 {
		t.Error("a missing directory was accepted")
	}
}

func run0() (string, string, int) {
	var out, errOut bytes.Buffer
	code := run(nil, &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestDenialsCommandReadsTheJournalWithFilters(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	mustOK(t, dir, "init", "--instance", "prod-a")
	if out := mustOK(t, dir, "denials"); !strings.Contains(out, "No denial") {
		t.Fatalf("empty journal:\n%s", out)
	}
	logger, err := audit.Open(audit.Options{Directory: filepath.Join(dir, "audit")})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		logger.Record(audit.Record{Principal: "partner-a", Context: "/root/catalog", Capacity: "matter/matter.read", Layer: audit.LayerResource,
			Reason: audit.ReasonResourceDenied, Resource: &audit.Resource{Kind: "matter", ID: "salaires", Action: "read"}, PermissionID: "p.partner-a.d0"})
	}
	logger.Record(audit.Record{Principal: "partner-b", Reason: audit.ReasonCapabilityDenied, Layer: audit.LayerCapability, Capacity: "matter/matter.write"})
	logger.Record(audit.Record{KeyID: "bk1_claimed", Reason: audit.ReasonBadSignature, Layer: audit.LayerAuthentication, Untrusted: true})
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}

	all := mustOK(t, dir, "denials")
	for _, want := range []string{"resource_denied", "matter/salaires:read", "×3", "[rule p.partner-a.d0]", "capability_denied", "(unauthenticated, claimed key bk1_claimed)"} {
		if !strings.Contains(all, want) {
			t.Errorf("denials lacks %q:\n%s", want, all)
		}
	}
	if out := mustOK(t, dir, "denials", "--principal", "partner-b"); strings.Contains(out, "partner-a") || !strings.Contains(out, "capability_denied") {
		t.Fatalf("principal filter:\n%s", out)
	}
	if out := mustOK(t, dir, "denials", "--reason", "bad_signature"); strings.Count(out, "\n") != 1 {
		t.Fatalf("reason filter:\n%s", out)
	}
	if out := mustOK(t, dir, "denials", "--since", "1h"); !strings.Contains(out, "resource_denied") {
		t.Fatalf("since filter:\n%s", out)
	}
	if out := mustOK(t, dir, "denials", "--since", "2000-01-01T00:00:00Z", "--limit", "1"); strings.Count(out, "\n") != 1 {
		t.Fatalf("limit:\n%s", out)
	}
	for _, args := range [][]string{{"denials", "--reason", "nope"}, {"denials", "--since", "hier"}, {"denials", "--limit", "0"}} {
		if _, _, code := sec(t, dir, args...); code == 0 {
			t.Errorf("%v accepted", args)
		}
	}
	if out := mustOK(t, dir, "doctor"); strings.Contains(out, "error:") {
		t.Fatalf("doctor on a directory holding a journal:\n%s", out)
	}
}

func TestActorsThroughTheCommandLine(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	public, _, _ := ed25519.GenerateKey(nil)
	mustOK(t, dir, "init", "--instance", "prod-a")
	mustOK(t, dir, "principal", "add", "partner-a", "--kind", "instance", "--key", base64.RawURLEncoding.EncodeToString(public))
	mustOK(t, dir, "grant", "add", "partner-a", "read", "/root/catalog/**")
	mustOK(t, dir, "grant", "add", "partner-a", "read", "/root/catalog/public/**", "--actor", "alice")
	mustOK(t, dir, "grant", "add", "partner-a", "read", "/root/catalog/public/**", "--actor", "default")

	check := func(want string, args ...string) {
		t.Helper()
		if out := mustOK(t, dir, args...); !strings.HasPrefix(out, want) {
			t.Errorf("%v:\nwant prefix %q, got\n%s", args, want, out)
		}
	}
	check("ALLOWED", "simulate", "partner-a", "read", "/root/catalog/public#matter:m", "--actor", "alice")
	check("DENIED", "simulate", "partner-a", "read", "/root/catalog/private#matter:m", "--actor", "alice")
	check("DENIED", "simulate", "partner-a", "read", "/root/catalog/public#matter:m", "--actor", "mallory")
	check("ALLOWED", "simulate", "partner-a", "read", "/root/catalog/public#matter:m") // default entry
	check("DENIED", "simulate", "partner-a", "read", "/root/catalog/private#matter:m")
	if out := mustOK(t, dir, "simulate", "partner-a", "read", "/root/catalog/private#matter:m", "--actor", "alice"); !strings.Contains(out, "actor") {
		t.Errorf("the refusal does not say the actor is what refused:\n%s", out)
	}
	if out := mustOK(t, dir, "grant", "list", "partner-a", "--actor", "alice"); !strings.Contains(out, "1. read /root/catalog/public/**") {
		t.Errorf("grant list for an actor:\n%s", out)
	}
	if out := mustOK(t, dir, "principal", "list"); !strings.Contains(out, "2 actor(s)") {
		t.Errorf("principal list:\n%s", out)
	}
	mustOK(t, dir, "apply")
	if _, _, code := sec(t, dir, "grant", "remove", "partner-a", "1", "--actor", "ghost"); code == 0 {
		t.Error("removing a grant of an unknown actor was accepted")
	}
	mustOK(t, dir, "grant", "remove", "partner-a", "1", "--actor", "alice")
	if out := mustOK(t, dir, "grant", "list", "partner-a", "--actor", "alice"); strings.Contains(out, "public") {
		t.Errorf("the actor's grant is still there:\n%s", out)
	}
}

func TestPeersAndFacadesThroughTheCommandLine(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	mustOK(t, dir, "init", "--instance", "prod-a")
	mustOK(t, dir, "principal", "add", "local.reports", "--kind", "local")
	mustOK(t, dir, "grant", "add", "local.reports", "read", "/root/reports/**")
	public, _, _ := ed25519.GenerateKey(nil)
	mustOK(t, dir, "principal", "add", "partner-a", "--kind", "instance", "--key", base64.RawURLEncoding.EncodeToString(public))
	mustOK(t, dir, "grant", "add", "partner-a", "call", "/root/reports#capacity:report.generate", "--as-owner", "local.reports")
	if out := mustOK(t, dir, "grant", "list", "partner-a"); !strings.Contains(out, "en tant que local.reports") {
		t.Fatalf("grant list:\n%s", out)
	}
	if _, _, code := sec(t, dir, "peer", "add", "partner-a", "--audience", "prod-b", "--interface", "secure-a", "--target", "http://clear.example"); code == 0 {
		t.Fatal("a clear-text peer was accepted")
	}
	mustOK(t, dir, "peer", "add", "partner-a", "--audience", "prod-b", "--interface", "secure-a", "--target", "https://partner.example:8443/brique")
	if out := mustOK(t, dir, "peer", "list"); !strings.Contains(out, "partner-a  audience=prod-b") {
		t.Fatalf("peer list:\n%s", out)
	}
	offlineKey, _, _ := ed25519.GenerateKey(nil)
	mustOK(t, dir, "principal", "add", "partner-offline", "--kind", "instance", "--key", base64.RawURLEncoding.EncodeToString(offlineKey))
	mustOK(t, dir, "peer", "add", "partner-offline", "--audience", "offline-instance")
	if out := mustOK(t, dir, "peer", "list"); !strings.Contains(out, "partner-offline  audience=offline-instance  file only") {
		t.Fatalf("file-only peer list:\n%s", out)
	}
	mustOK(t, dir, "apply")
	if out := mustOK(t, dir, "doctor"); strings.Contains(out, "ERREUR") {
		t.Fatalf("doctor:\n%s", out)
	}
}

// Two instances recognize each other with nothing but the commands: one prints its public
// key, the other registers it, and the private key never appears in the output.
func TestKeyShowGivesTheOtherInstanceWhatItNeeds(t *testing.T) {
	a := filepath.Join(t.TempDir(), "security")
	b := filepath.Join(t.TempDir(), "security")
	mustOK(t, a, "init", "--instance", "prod-a")
	mustOK(t, b, "init", "--instance", "prod-b")

	out := mustOK(t, a, "key", "show")
	var public string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "brique-sec principal add prod-a --kind instance --key ") {
			public = strings.Fields(line)[len(strings.Fields(line))-1]
		}
	}
	if public == "" {
		t.Fatalf("key show does not print the command for the peer:\n%s", out)
	}
	mustOK(t, b, "principal", "add", "prod-a", "--kind", "instance", "--key", public)
	if list := mustOK(t, b, "principal", "list"); !strings.Contains(list, "prod-a") {
		t.Fatalf("the peer did not register the advertised key:\n%s", list)
	}
	privateKey, err := os.ReadFile(filepath.Join(a, secadmin.MessageKeyFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, string(privateKey)) || strings.Contains(out, "PRIVATE KEY") {
		t.Fatalf("key show printed private material:\n%s", out)
	}
	if _, _, code := sec(t, a, "key"); code == 0 {
		t.Fatal("key without a subcommand succeeded")
	}
}

// The instance carries who may do what and the machine keeps the keys and the signed policy:
// with --root the commands find both.
func TestInstanceAndMachineThroughTheCommandLine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("BRIQUE_SECURITY_DIR", "")
	// The instance directory holds root/ and, next to it, security/.
	instanceDir := filepath.Join(t.TempDir(), "my-instance")
	instance := filepath.Join(instanceDir, "root")
	if err := os.MkdirAll(instance, 0o755); err != nil {
		t.Fatal(err)
	}
	admin := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := run(append([]string{"--root", instance}, args...), &out, &errOut); code != 0 {
			t.Fatalf("brique-sec %v failed (%d): %s%s", args, code, out.String(), errOut.String())
		}
		return out.String()
	}

	if out := admin("init", "--instance", "monsite"); !strings.Contains(out, "-root_path "+instance) {
		t.Fatalf("init does not tell how to start the engine:\n%s", out)
	}
	public, _, _ := ed25519.GenerateKey(nil)
	admin("principal", "add", "partner-a", "--kind", "instance", "--key", base64.RawURLEncoding.EncodeToString(public))
	admin("grant", "add", "partner-a", "read", "/root/catalog/**")
	admin("peer", "add", "partner-a", "--audience", "prod-b", "--interface", "secure-a", "--target", "https://partner.example/brique")
	if out := admin("apply"); !strings.Contains(out, "g000002") {
		t.Fatalf("apply:\n%s", out)
	}
	if out := admin("doctor"); strings.Contains(out, "error:") {
		t.Fatalf("doctor on the split layout:\n%s", out)
	}
	if out := admin("key", "show"); !strings.Contains(out, "principal add monsite") {
		t.Fatalf("key show:\n%s", out)
	}

	if _, err := os.Stat(filepath.Join(instanceDir, "security", "access.json")); err != nil {
		t.Errorf("the instance lacks its access source")
	}
	if _, err := os.Stat(filepath.Join(instanceDir, "security", "generations")); err == nil {
		t.Error("the instance carries signed generations by default")
	}
	machine := filepath.Join(home, ".brique", "monsite")
	for _, rel := range []string{"keys/message-signer.pem", "generations/g000002/trust-policy.json"} {
		if _, err := os.Stat(filepath.Join(machine, filepath.FromSlash(rel))); err != nil {
			t.Errorf("the machine lacks %s", rel)
		}
	}
	// Without --root and --dir there is nothing to administer.
	var out, errOut bytes.Buffer
	if code := run([]string{"principal", "list"}, &out, &errOut); code == 0 {
		t.Fatal("a command ran with no instance and no directory")
	}
}

// The HTTPS side in a few commands: a certificate made on the machine, the interface written in
// the context.json without any path of the machine, the certificate of a peer trusted, and a
// certificate regenerated on demand.
func TestTLSCommandsMakeTheHTTPSInterfaceWork(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	t.Setenv("BRIQUE_SECURITY_DIR", "")
	template, err := os.ReadFile("../../templates/instance/root/context.json")
	if err != nil {
		t.Fatal(err)
	}
	instance := filepath.Join(t.TempDir(), "my-instance", "root")
	if err := os.MkdirAll(instance, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instance, "context.json"), template, 0o644); err != nil {
		t.Fatal(err)
	}
	admin := func(args ...string) (string, int) {
		var out, errOut bytes.Buffer
		code := run(append([]string{"--root", instance}, args...), &out, &errOut)
		return out.String() + errOut.String(), code
	}
	if out, code := admin("tls", "init", "--host", "mon-hote.exemple"); code == 0 {
		t.Fatalf("a certificate was made before init:\n%s", out)
	}
	if out, code := admin("init", "--instance", "monsite"); code != 0 {
		t.Fatal(out)
	}
	if out, code := admin("tls", "init"); code == 0 || !strings.Contains(out, "--host") {
		t.Fatalf("tls init without a host:\n%s", out)
	}
	out, code := admin("tls", "init", "--host", "mon-hote.exemple", "--host", "127.0.0.1", "--addr", "127.0.0.1:9443")
	if code != 0 || !strings.Contains(out, "HTTPS interface   : added") || !strings.Contains(out, "mon-hote.exemple, 127.0.0.1") {
		t.Fatalf("tls init:\n%s", out)
	}
	context, _ := os.ReadFile(filepath.Join(instance, "context.json"))
	if !strings.Contains(string(context), `"addr": "127.0.0.1:9443"`) || strings.Contains(string(context), home) || strings.Contains(string(context), "tls_cert_file") {
		t.Fatalf("the context.json names a file of the machine or lacks the interface:\n%s", context)
	}
	machine := filepath.Join(home, ".brique", "monsite", "tls")
	for _, name := range []string{"cert.pem", "key.pem"} {
		if _, err := os.Stat(filepath.Join(machine, name)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if out, code := admin("tls", "init", "--host", "mon-hote.exemple"); code == 0 || !strings.Contains(out, "--force") {
		t.Fatalf("a second tls init replaced the certificate:\n%s", out)
	}
	if out, code := admin("tls", "init", "--host", "mon-hote.exemple", "--force"); code != 0 || !strings.Contains(out, "already present") {
		t.Fatalf("regenerating:\n%s", out)
	}
	shown, code := admin("tls", "show")
	if code != 0 || !strings.Contains(shown, "SHA-256 fingerprint") || !strings.Contains(shown, "Accepted peer certificates: 0") {
		t.Fatalf("tls show:\n%s", shown)
	}
	inspected, code := admin("tls", "inspect", "--json", filepath.Join(machine, "cert.pem"))
	var inspection struct {
		Certificates []struct {
			Fingerprint string `json:"fingerprint"`
			Problem     string `json:"problem"`
		} `json:"certificates"`
	}
	if code != 0 || json.Unmarshal([]byte(inspected), &inspection) != nil || len(inspection.Certificates) != 1 ||
		inspection.Certificates[0].Problem != "" || !strings.Contains(shown, inspection.Certificates[0].Fingerprint) {
		t.Fatalf("tls inspect:\n%s", inspected)
	}
	if out, code := admin("tls", "trust", filepath.Join(machine, "cert.pem"), "--fingerprint", strings.Repeat("0", 64)); code == 0 {
		t.Fatalf("trusted under another fingerprint:\n%s", out)
	}
	if out, code := admin("tls", "trust", filepath.Join(machine, "cert.pem"), "--fingerprint", inspection.Certificates[0].Fingerprint); code != 0 || !strings.Contains(out, "1 certificate") {
		t.Fatalf("tls trust:\n%s", out)
	}
	publicCertificate, err := os.ReadFile(filepath.Join(machine, "cert.pem"))
	if err != nil {
		t.Fatal(err)
	}
	withStdin(t, string(publicCertificate))
	if out, code := admin("tls", "trust", "-"); code != 0 || !strings.Contains(out, "0 certificate") {
		t.Fatalf("trust the same certificate from stdin:\n%s", out)
	}
	if shown, _ = admin("tls", "show"); !strings.Contains(shown, "Accepted peer certificates: 1") {
		t.Fatalf("tls show after trust:\n%s", shown)
	}
	if strings.Contains(out, "PRIVATE") {
		t.Fatal("private material was printed")
	}
}

// A restricted wrapper calls another instance only with send on that peer (SECURITY.md §3.11).
func TestSendLetsALocalPrincipalCallAPeer(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	public, _, _ := ed25519.GenerateKey(nil)
	key := base64.RawURLEncoding.EncodeToString(public)
	mustOK(t, dir, "init", "--instance", "prod-a")
	mustOK(t, dir, "principal", "add", "alice", "--kind", "instance", "--key", key)
	mustOK(t, dir, "principal", "add", "local.pilot", "--kind", "local")
	if out := mustOK(t, dir, "simulate", "local.pilot", "send", "@ext_alice"); !strings.HasPrefix(out, "DENIED") {
		t.Fatalf("no send yet:\n%s", out)
	}
	mustOK(t, dir, "grant", "add", "local.pilot", "send", "@ext_alice")
	if out := mustOK(t, dir, "simulate", "local.pilot", "send", "@ext_alice"); !strings.HasPrefix(out, "ALLOWED") || !strings.Contains(out, "right no. 1") {
		t.Fatalf("simulate send:\n%s", out)
	}
	if out := mustOK(t, dir, "grant", "list", "local.pilot"); !strings.Contains(out, "1. send @ext_alice") {
		t.Fatalf("grant list:\n%s", out)
	}
	if out := mustOK(t, dir, "apply"); !strings.Contains(out, "installed") {
		t.Fatalf("apply:\n%s", out)
	}
	for _, args := range [][]string{
		{"grant", "add", "alice", "send", "@ext_alice"},        // an instance never holds send
		{"grant", "add", "local.pilot", "send", "@ext_nobody"}, // not a principal
		{"grant", "add", "local.pilot", "send", "/root/x"},     // not a peer
		{"simulate", "local.pilot", "send", "/root/x"},         // not a peer
	} {
		before := mustOK(t, dir, "grant", "list", "local.pilot")
		if _, _, code := sec(t, dir, args...); code == 0 {
			t.Fatalf("brique-sec %v must fail", args)
		}
		if after := mustOK(t, dir, "grant", "list", "local.pilot"); after != before {
			t.Fatalf("a refused grant must leave the source unchanged:\n%s\n%s", before, after)
		}
	}
}

// Granting or withdrawing send is a change of access: diff shows it and apply installs it, so that a
// withdrawal is never left out of the active generation.
func TestSendIsAChangeOfAccess(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "security")
	public, _, _ := ed25519.GenerateKey(nil)
	mustOK(t, dir, "init", "--instance", "prod-a")
	mustOK(t, dir, "principal", "add", "alice", "--kind", "instance", "--key", base64.RawURLEncoding.EncodeToString(public))
	mustOK(t, dir, "principal", "add", "local.pilot", "--kind", "local")
	mustOK(t, dir, "grant", "add", "local.pilot", "read", "/root/nowhere")
	mustOK(t, dir, "apply")
	mustOK(t, dir, "grant", "add", "local.pilot", "send", "@ext_alice")
	if out := mustOK(t, dir, "diff"); !strings.Contains(out, "send @ext_alice") {
		t.Fatalf("diff does not show the new send:\n%s", out)
	}
	if out := mustOK(t, dir, "apply"); !strings.Contains(out, "g000003 installed") {
		t.Fatalf("granting send installs a generation:\n%s", out)
	}
	mustOK(t, dir, "grant", "remove", "local.pilot", "2")
	if out := mustOK(t, dir, "diff"); !strings.Contains(out, "send @ext_alice") {
		t.Fatalf("diff does not show the withdrawn send:\n%s", out)
	}
	if out := mustOK(t, dir, "apply"); !strings.Contains(out, "g000004 installed") {
		t.Fatalf("withdrawing send installs a generation:\n%s", out)
	}
}
