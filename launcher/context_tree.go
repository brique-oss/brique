/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"

	"brique_engine/engine/execution"
)

func walkDeclaredContexts(root string, visit func(address, directory string, config execution.ExecutionCfg) error) error {
	var walk func(string, string) error
	walk = func(address, directory string) error {
		if actual, err := filepath.EvalSymlinks(directory); err != nil || actual != directory {
			return fmt.Errorf("%s: Context directory is not available at its canonical path", address)
		}
		raw, err := readColdFile(filepath.Join(directory, "context.json"), 1<<20)
		if err != nil {
			return fmt.Errorf("%s: %w", address, err)
		}
		var descriptor struct {
			Brique struct {
				Children     []string `json:"children_list"`
				EngineConfig struct {
					Execution map[string]any `json:"execution"`
				} `json:"engine_config"`
			} `json:"brique"`
		}
		if err := json.Unmarshal(raw, &descriptor); err != nil {
			return fmt.Errorf("%s: %w", address, err)
		}
		if err := visit(address, directory, execution.ParseExecutionCfg(descriptor.Brique.EngineConfig.Execution)); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, child := range descriptor.Brique.Children {
			if child == "." || path.Base(child) != child || !fs.ValidPath(child) || !filepath.IsLocal(child) ||
				filepath.Base(child) != child || len(address) > 2048 || seen[child] {
				return fmt.Errorf("%s: invalid child Context %s", address, child)
			}
			seen[child] = true
			if err := walk(address+"/"+child, filepath.Join(directory, child)); err != nil {
				return err
			}
		}
		return nil
	}
	return walk("/root", root)
}
