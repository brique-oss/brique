/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package execution

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/configuration"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

func preparedInventory(frame *junction.ContextRegistry) *deployment.Prepared {
	if frame != nil {
		if provider, ok := frame.CtxCommReg.(junction.PreparedWrapperProvider); ok {
			return provider.PreparedWrappers()
		}
	}
	return nil
}

// NewContextExecutionLoop validates a prepared Context before creating its
// execution family. The development entry point remains available to tests.
func NewContextExecutionLoop(frame *junction.ContextRegistry, raw map[string]any) (*ExecutionLoop, error) {
	cfg, err := PreparedExecutionConfig(string(frame.CtxId), raw, preparedInventory(frame))
	if err != nil {
		return nil, err
	}
	return newExecutionLoop(frame, cfg), nil
}

// PreparedExecutionConfig uses the existing descriptor for process controls
// and secret requirements, once its exact Wrapper definitions match the
// inventory. Commands and paths are resolved only from the prepared image.
func PreparedExecutionConfig(context string, raw map[string]any, inventory *deployment.Prepared) (ExecutionCfg, error) {
	cfg := ParseExecutionCfg(raw)
	if inventory == nil {
		return cfg, nil
	}
	definitions, hasDefinitions := raw[configuration.KeyWrappers]
	objects, ok := definitions.([]any)
	if hasDefinitions && !ok || len(objects) != inventory.ContextCount(context) || len(objects) != len(cfg.Wrappers) {
		return ExecutionCfg{}, fmt.Errorf("context %s: wrapper list differs from the prepared inventory", context)
	}
	seen := make(map[string]bool, len(cfg.Wrappers))
	for i := range cfg.Wrappers {
		wrapper := &cfg.Wrappers[i]
		if seen[wrapper.Name] {
			return ExecutionCfg{}, fmt.Errorf("context %s: duplicate prepared wrapper %s", context, wrapper.Name)
		}
		seen[wrapper.Name] = true
		definition := objects[i].(map[string]any) // length check rejects entries skipped by ParseExecutionCfg
		digest, err := deployment.DefinitionDigest(definition)
		if err != nil {
			return ExecutionCfg{}, fmt.Errorf("context %s: invalid wrapper definition", context)
		}
		command, err := inventory.Resolve(context, wrapper.Name, wrapper.Mode, digest)
		if err != nil {
			return ExecutionCfg{}, err
		}
		for name, value := range wrapper.Run.Env {
			if preparedLoaderVariable(name) || name == "BRIQUE_WRAPPER_NAME" && value != wrapper.Name {
				return ExecutionCfg{}, fmt.Errorf("wrapper %s: prepared mode reserves loading variable %s", wrapper.Name, name)
			}
		}
		for _, secret := range wrapper.Run.Secrets {
			if preparedLoaderVariable(secret.Env) {
				return ExecutionCfg{}, fmt.Errorf("wrapper %s: secret targets a reserved loading variable", wrapper.Name)
			}
		}
		wrapper.prepared = true
		wrapper.Build = nil
		wrapper.Watch = nil
		wrapper.SourceCheckIntervalMs = 0
		wrapper.Run.Cmd = command
		wrapper.Run.Shell = false
	}
	return cfg, nil
}

func preparedLoaderVariable(name string) bool {
	if strings.HasPrefix(name, "LD_") || strings.HasPrefix(name, "PYTHON") || strings.HasPrefix(name, "DYLD_") {
		return true
	}
	switch name {
	case "PATH", "HOME", "BASH_ENV", "ENV", "NODE_OPTIONS", "NODE_PATH", "BRIQUE_WRAPPER_LIB",
		"BRIQUE_CTX_DIR", "BRIQUE_CTX_ID", "BRIQUE_WS_URL", "BRIQUE_WS_ADDR", "BRIQUE_WRAPPER_STORE",
		"BRIQUE_WORKDIR", "BRIQUE_WRAPPER_SRC_DIR", "BRIQUE_WRAPPER_BUILD_DIR", "BRIQUE_WRAPPER_SECRETS":
		return true
	default:
		return false
	}
}

// ValidatePreparedBindings keeps an invalid native binding out of a Context
// before startup or replacement. Dispatch checks again when it reads a
// descriptor, since the instance is allowed to change in the meantime.
func ValidatePreparedBindings(directory, context string, inventory *deployment.Prepared) error {
	capRoot := filepath.Join(directory, shared.ContextDirCapacity)
	entries, err := os.ReadDir(capRoot)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("context %s: read capacity directory: %w", context, err)
	}
	lookup := ExecutionLoop{capRoot: capRoot}
	for _, file := range entries {
		name, ok := strings.CutSuffix(file.Name(), ".json")
		if !ok || file.IsDir() {
			continue
		}
		entry, valid, _ := lookup.readCapEntry(name)
		if !valid {
			return fmt.Errorf("context %s: invalid capacity descriptor %s", context, file.Name())
		}
		if (entry.Kind == "compiled" || entry.Kind == "interpreted") &&
			!inventory.AllowsBinding(entry.Wrapper, entry.Kind, context, name) {
			return fmt.Errorf("context %s: capacity %s references a binding absent from the prepared inventory", context, name)
		}
	}
	return nil
}
