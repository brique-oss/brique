/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

var imageReference = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]*@sha256:[a-f0-9]{64}$`)

func validateImageReference(image string) error {
	if !imageReference.MatchString(image) {
		return errors.New("enter an image repository followed by @sha256 and its digest")
	}
	return nil
}

// ReadDeploymentWrapperDefinition reads the situated definition used by both
// the CLI and the Launcher when sealing prepared Linux artifacts.
func ReadDeploymentWrapperDefinition(root *os.Root, context, wrapper string) (map[string]any, error) {
	name := "context.json"
	if context != "/root" {
		name = strings.TrimPrefix(context, "/root/") + "/" + name
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, fmt.Errorf("context %s: %w", context, err)
	}
	defer file.Close()
	const maxDescriptor = 1 << 20
	var descriptor struct {
		Brique struct {
			EngineConfig struct {
				Execution struct {
					Wrappers []map[string]any `json:"wrappers"`
				} `json:"execution"`
			} `json:"engine_config"`
		} `json:"brique"`
	}
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > maxDescriptor {
		return nil, fmt.Errorf("context %s: invalid descriptor", context)
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxDescriptor+1))
	if err != nil || len(raw) > maxDescriptor || json.Unmarshal(raw, &descriptor) != nil {
		return nil, fmt.Errorf("context %s: invalid descriptor", context)
	}
	var found map[string]any
	for _, entry := range descriptor.Brique.EngineConfig.Execution.Wrappers {
		if entry["wrapper_name"] == wrapper {
			if found != nil {
				return nil, fmt.Errorf("context %s: duplicate Wrapper %s", context, wrapper)
			}
			found = entry
		}
	}
	if found == nil {
		return nil, fmt.Errorf("context %s: Wrapper %s is absent", context, wrapper)
	}
	return found, nil
}
