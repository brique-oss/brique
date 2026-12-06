/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package context

import (
	"fmt"
	"os"
	"path/filepath"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/execution"
	"brique_engine/engine/junction"
	"brique_engine/engine/shared"
)

// ValidatePreparedTree checks every declared Context before a prepared engine
// opens its listeners. Context creation checks the same execution block later,
// including after a Context restart.
func ValidatePreparedTree(root string, inventory *deployment.Prepared) error {
	return validatePreparedSubtree(root, shared.RootContextID, inventory)
}

func (c *ContextLoop) validatePreparedChild(name string) error {
	if provider, ok := c.frame.CtxCommReg.(junction.PreparedWrapperProvider); ok {
		return validatePreparedSubtree(filepath.Join(c.dir, name), c.frame.CtxId+"/"+name, provider.PreparedWrappers())
	}
	return nil
}

func validatePreparedSubtree(root, rootID string, inventory *deployment.Prepared) error {
	if inventory == nil {
		return nil
	}
	seen := make(map[string]bool)
	var visit func(string, string, int) error
	visit = func(dir, id string, depth int) error {
		if depth > 128 || len(seen) >= 65536 {
			return fmt.Errorf("prepared context tree exceeds deployment bounds")
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("prepared context %s is missing or is not a directory", id)
		}
		desc, err := LoadContextDescriptor(dir, id)
		if err != nil {
			return fmt.Errorf("prepared context %s: %w", id, err)
		}
		raw, ok := desc.EngineConfig[shared.FamilyExecution].(map[string]any)
		if !ok {
			return fmt.Errorf("prepared context %s has no execution configuration", id)
		}
		if _, err := execution.PreparedExecutionConfig(id, raw, inventory); err != nil {
			return err
		}
		if err := execution.ValidatePreparedBindings(dir, id, inventory); err != nil {
			return err
		}
		seen[id] = true
		for _, name := range desc.Children {
			if err := visit(filepath.Join(dir, name), id+"/"+name, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := visit(root, rootID, 0); err != nil {
		return err
	}
	if missing := inventory.MissingOwner(rootID, seen); missing != "" {
		return fmt.Errorf("prepared wrapper owner %s is absent from the instance", missing)
	}
	return nil
}
