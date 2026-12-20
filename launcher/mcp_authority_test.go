/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// mcpAuthorityFixture initializes a real BriqueSec security for a small instance whose agentic context declares
// the authority secret in two wrappers and whose mcp/client context declares the gateway.
func mcpAuthorityFixture(t *testing.T, declare bool) (security, root string, sec func(...string) string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a POSIX home directory")
	}
	base := t.TempDir()
	keepGoCaches(t)
	t.Setenv("HOME", filepath.Join(base, "home"))
	security = filepath.Join(base, "brique-sec")
	build := exec.Command("go", "build", "-o", security, "../cmd/brique-sec")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build brique-sec: %v\n%s", err, output)
	}
	root = filepath.Join(base, "instance", "root")
	secret := `{"name":"mcp_authority_key","env":"MCP_AUTHORITY_KEY","optional":true}`
	if !declare {
		secret = `{"name":"other","env":"OTHER","optional":true}`
	}
	agentic := `{"brique":{"engine_config":{"execution":{"wrappers":[` +
		`{"wrapper_name":"agentic_core_python","run":{"secrets":[` + secret + `]}},` +
		`{"wrapper_name":"agentic_core_rust","run":{"secrets":[` + secret + `]}},` +
		`{"wrapper_name":"unrelated","run":{"secrets":[]}}]}}}}`
	gateway := `{"brique":{"engine_config":{"execution":{"wrappers":[{"wrapper_name":"client_mcp_gateway"}]}}}}`
	for path, content := range map[string]string{
		"agentic/context.json":    agentic,
		"mcp/client/context.json": gateway,
		"context.json":            `{"brique":{}}`,
	} {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sec = func(args ...string) string {
		t.Helper()
		output, err := exec.Command(security, append([]string{"--root", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("brique-sec %s: %v\n%s", strings.Join(args, " "), err, output)
		}
		return string(output)
	}
	sec("init", "--instance", "mcp-authority-test", "--solo")
	return security, root, sec
}

func TestProvisionMCPAuthorityStoresAuthorizesRegistersAndApplies(t *testing.T) {
	security, root, sec := mcpAuthorityFixture(t, true)
	result, err := ProvisionMCPAuthority(context.Background(), security, root)
	if err != nil || result.Skipped != "" {
		t.Fatalf("provision: %+v, %v", result, err)
	}
	if strings.Join(result.Wrappers, ",") != "agentic_core_python,agentic_core_rust" {
		t.Fatalf("authorized wrappers = %v, want exactly the two declaring ones", result.Wrappers)
	}
	key, err := base64.RawURLEncoding.DecodeString(result.PublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		t.Fatalf("public key %q is not a base64url Ed25519 key", result.PublicKey)
	}

	var overview struct {
		Secrets []struct {
			Name     string   `json:"name"`
			Stored   bool     `json:"stored"`
			Wrappers []string `json:"wrappers"`
		} `json:"secrets"`
		WrapperFiles []struct {
			Wrapper string   `json:"wrapper"`
			Files   []string `json:"files"`
		} `json:"wrapper_files"`
	}
	if err := json.Unmarshal([]byte(sec("overview", "--json")), &overview); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, secret := range overview.Secrets {
		if secret.Name == mcpAuthoritySecret {
			found = secret.Stored && strings.Join(secret.Wrappers, ",") == "agentic_core_python,agentic_core_rust"
		}
	}
	if !found {
		t.Fatalf("secret not stored for the two wrappers: %+v", overview.Secrets)
	}
	installed := false
	for _, group := range overview.WrapperFiles {
		installed = installed || group.Wrapper == mcpGatewayWrapper && strings.Contains(strings.Join(group.Files, ","), "registry.json")
	}
	if !installed {
		t.Fatalf("registry not installed for the gateway: %+v", overview.WrapperFiles)
	}

	raw, err := os.ReadFile(filepath.Join(filepath.Dir(root), "security", mcpRegistryFile))
	if err != nil {
		t.Fatal(err)
	}
	var registry struct {
		Format    string         `json:"format"`
		Version   int            `json:"version"`
		Authority string         `json:"authority_public_key"`
		Servers   map[string]any `json:"servers"`
	}
	if err := json.Unmarshal(raw, &registry); err != nil || registry.Format != mcpRegistryFormat || registry.Version != 1 ||
		registry.Authority != result.PublicKey || registry.Servers == nil || len(registry.Servers) != 0 {
		t.Fatalf("registry = %s (%v)", raw, err)
	}
	if !strings.Contains(sec("diff"), "No difference") {
		t.Fatal("the policy authorizing the secret was not applied")
	}

	again, err := ProvisionMCPAuthority(context.Background(), security, root)
	if err != nil || !strings.Contains(again.Skipped, "already stored") || again.PublicKey != "" {
		t.Fatalf("second provisioning must keep the first key: %+v, %v", again, err)
	}
	if after, _ := os.ReadFile(filepath.Join(filepath.Dir(root), "security", mcpRegistryFile)); string(after) != string(raw) {
		t.Fatal("the registry was rewritten by a second provisioning")
	}
}

func TestProvisionMCPAuthorityKeepsAnExistingAuthorityAndNeedsADeclaration(t *testing.T) {
	security, root, sec := mcpAuthorityFixture(t, true)
	existing := `{"format":"brique-mcp-registry","version":3,"authority_public_key":"bVFU-U6AzYI_uiQsE3QDqpHrNOwcf7ykAH79W5BOT5E","servers":{}}`
	path := filepath.Join(filepath.Dir(root), "security", mcpRegistryFile)
	if err := os.WriteFile(path, []byte(existing), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := ProvisionMCPAuthority(context.Background(), security, root)
	if err != nil || !strings.Contains(result.Skipped, "already names an authority key") {
		t.Fatalf("existing authority: %+v, %v", result, err)
	}
	if strings.Contains(sec("overview", "--json"), mcpAuthoritySecret) {
		t.Fatal("a key was stored although the registry names another authority")
	}
	if raw, _ := os.ReadFile(path); string(raw) != existing {
		t.Fatal("the existing registry was changed")
	}

	security, root, _ = mcpAuthorityFixture(t, false)
	result, err = ProvisionMCPAuthority(context.Background(), security, root)
	if err != nil || !strings.Contains(result.Skipped, "no wrapper") {
		t.Fatalf("no declaration: %+v, %v", result, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "security", mcpRegistryFile)); !os.IsNotExist(err) {
		t.Fatal("a registry was written for an instance without the authority")
	}
}
