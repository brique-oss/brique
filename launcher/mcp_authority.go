/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"brique_engine/platform/filesystem"
)

// The MCP authority of Agentic (root/mcp/document/mcp_operations.md §4): the seed Agentic signs its gateway
// calls with, and its public key in the registry the gateway verifies them against.
const (
	mcpAuthoritySecret   = "mcp_authority_key"
	mcpGatewayWrapper    = "client_mcp_gateway"
	mcpRegistryFile      = "mcp_registry.json"
	mcpRegistryFormat    = "brique-mcp-registry"
	maxMCPRegistryBytes  = 1 << 20
	maxContextDescriptor = 4 << 20
)

// MCPAuthorityResult says what the provisioning did. Skipped explains why nothing was provisioned.
type MCPAuthorityResult struct {
	PublicKey string   `json:"public_key,omitempty"`
	Wrappers  []string `json:"wrappers,omitempty"`
	Skipped   string   `json:"skipped,omitempty"`
}

// ProvisionMCPAuthority creates the MCP authority of a new instance: an Ed25519 seed stored as a BriqueSec secret
// for the wrappers that declare it, and its public key in security/mcp_registry.json, installed for the gateway.
// It never overwrites an existing secret or authority key. root is the instance's root/ folder. An error names
// what was done before the failing step, so the person can finish by hand.
func ProvisionMCPAuthority(ctx context.Context, securityBinary, root string) (MCPAuthorityResult, error) {
	wrappers, err := wrappersDeclaringSecret(root, mcpAuthoritySecret)
	if err != nil {
		return MCPAuthorityResult{}, fmt.Errorf("MCP authority: %w", err)
	}
	if len(wrappers) == 0 {
		return MCPAuthorityResult{Skipped: "no wrapper of this instance declares " + mcpAuthoritySecret}, nil
	}
	run := func(input []byte, args ...string) (string, error) {
		command := exec.CommandContext(ctx, securityBinary, append([]string{"--root", root}, args...)...)
		if input != nil {
			command.Stdin = bytes.NewReader(input)
		}
		var output bytes.Buffer
		command.Stdout, command.Stderr = &output, &output
		if err := command.Run(); err != nil {
			message := strings.TrimSpace(output.String())
			if len(message) > 1000 {
				message = message[len(message)-1000:]
			}
			return "", fmt.Errorf("brique-sec %s: %v: %s", args[0], err, message)
		}
		return output.String(), nil
	}

	stored, err := secretStored(run, mcpAuthoritySecret)
	if err != nil {
		return MCPAuthorityResult{}, fmt.Errorf("MCP authority not provisioned: %w", err)
	}
	if stored {
		return MCPAuthorityResult{Skipped: "the secret " + mcpAuthoritySecret + " is already stored; it was kept"}, nil
	}
	registryPath := filepath.Join(filepath.Dir(root), "security", mcpRegistryFile)
	registry, err := readMCPRegistry(registryPath)
	if err != nil {
		return MCPAuthorityResult{}, fmt.Errorf("MCP authority not provisioned: %w", err)
	}
	if key, _ := registry["authority_public_key"].(string); key != "" {
		return MCPAuthorityResult{Skipped: "security/" + mcpRegistryFile + " already names an authority key; it was kept"}, nil
	}

	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return MCPAuthorityResult{}, fmt.Errorf("MCP authority not provisioned: %w", err)
	}
	seed := []byte(base64.RawURLEncoding.EncodeToString(private.Seed()))
	clear(private)
	_, err = run(seed, "secret", "add", mcpAuthoritySecret)
	clear(seed)
	if err != nil {
		return MCPAuthorityResult{}, fmt.Errorf("MCP authority not provisioned: %w", err)
	}
	result := MCPAuthorityResult{PublicKey: base64.RawURLEncoding.EncodeToString(public)}
	done := "the key is stored"
	for _, wrapper := range wrappers {
		if _, err := run(nil, "secret", "allow", mcpAuthoritySecret, wrapper); err != nil {
			return result, fmt.Errorf("MCP authority: %s, but authorizing %s failed: %w", done, wrapper, err)
		}
		result.Wrappers = append(result.Wrappers, wrapper)
	}
	done = "the key is stored and authorized"

	if registry == nil {
		registry = map[string]any{"format": mcpRegistryFormat, "version": 1, "servers": map[string]any{}}
	} else {
		version, _ := registry["version"].(float64)
		registry["version"] = int64(version) + 1
	}
	registry["authority_public_key"] = result.PublicKey
	content, err := json.MarshalIndent(registry, "", "  ")
	if err == nil {
		err = filesystem.WriteFileAtomic(registryPath, append(content, '\n'), 0o600)
	}
	if err != nil {
		return result, fmt.Errorf("MCP authority: %s, but writing security/%s failed: %w", done, mcpRegistryFile, err)
	}
	done += ", and its public key is in security/" + mcpRegistryFile
	if declared, err := wrapperDeclared(root, mcpGatewayWrapper); err != nil {
		return result, fmt.Errorf("MCP authority: %s, but the gateway could not be found: %w", done, err)
	} else if declared {
		if _, err := run(nil, "wrapper-file", "install", mcpGatewayWrapper, "registry.json", registryPath); err != nil {
			return result, fmt.Errorf("MCP authority: %s, but installing it for %s failed: %w", done, mcpGatewayWrapper, err)
		}
		done += " and installed for the gateway"
	}
	if _, err := run(nil, "apply"); err != nil {
		return result, fmt.Errorf("MCP authority: %s, but applying the policy failed: %w", done, err)
	}
	return result, nil
}

func secretStored(run func([]byte, ...string) (string, error), name string) (bool, error) {
	output, err := run(nil, "overview", "--json")
	if err != nil {
		return false, err
	}
	var overview struct {
		Secrets []struct {
			Name   string `json:"name"`
			Stored bool   `json:"stored"`
		} `json:"secrets"`
	}
	if err := json.Unmarshal([]byte(output), &overview); err != nil {
		return false, errors.New("BriqueSec returned an unreadable inventory")
	}
	for _, secret := range overview.Secrets {
		if secret.Name == name && secret.Stored {
			return true, nil
		}
	}
	return false, nil
}

// readMCPRegistry reads the registry as a generic document so a rewrite keeps every field it does not know.
func readMCPRegistry(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if len(raw) > maxMCPRegistryBytes {
		return nil, fmt.Errorf("security/%s is too large", mcpRegistryFile)
	}
	var registry map[string]any
	if err := json.Unmarshal(raw, &registry); err != nil || registry["format"] != mcpRegistryFormat {
		return nil, fmt.Errorf("security/%s is not a %s document", mcpRegistryFile, mcpRegistryFormat)
	}
	return registry, nil
}

type contextWrapper struct {
	Name string `json:"wrapper_name"`
	Run  struct {
		Secrets []struct {
			Name string `json:"name"`
		} `json:"secrets"`
	} `json:"run"`
}

// contextWrappers lists the wrappers declared by every context.json under root, skipping generated folders.
func contextWrappers(root string) ([]contextWrapper, error) {
	var wrappers []contextWrapper
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			switch entry.Name() {
			case "build", "target", "node_modules", "venv", ".venv", "__pycache__", "trace", "tmp":
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() != "context.json" || !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() > maxContextDescriptor {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		var descriptor struct {
			Brique struct {
				EngineConfig struct {
					Execution struct {
						Wrappers []contextWrapper `json:"wrappers"`
					} `json:"execution"`
				} `json:"engine_config"`
			} `json:"brique"`
		}
		if json.Unmarshal(raw, &descriptor) == nil {
			wrappers = append(wrappers, descriptor.Brique.EngineConfig.Execution.Wrappers...)
		}
		return nil
	})
	return wrappers, err
}

func wrappersDeclaringSecret(root, secret string) ([]string, error) {
	wrappers, err := contextWrappers(root)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, wrapper := range wrappers {
		for _, declared := range wrapper.Run.Secrets {
			if declared.Name == secret && wrapper.Name != "" && !slices.Contains(names, wrapper.Name) {
				names = append(names, wrapper.Name)
			}
		}
	}
	slices.Sort(names)
	return names, nil
}

func wrapperDeclared(root, name string) (bool, error) {
	wrappers, err := contextWrappers(root)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(wrappers, func(wrapper contextWrapper) bool { return wrapper.Name == name }), nil
}
