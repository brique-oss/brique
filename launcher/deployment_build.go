/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"brique_engine/contracts/deployment"
	"brique_engine/deploy"
)

type deploymentBuild struct {
	Runtime      string `json:"runtime"`
	BuilderImage string `json:"builder_image"`
	Artifacts    string `json:"artifacts"`
	Plan         string `json:"plan"`
	BaseImage    string `json:"base_image"`
	Tag          string `json:"tag"`
}

var registryTag = regexp.MustCompile(`^[a-z0-9][a-z0-9.:-]*/[a-z0-9][a-z0-9_./-]*:[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

func (build deploymentBuild) image(ctx context.Context, instance Instance, platform, work string) (string, error) {
	if !registryTag.MatchString(build.Tag) || !filepath.IsAbs(build.Runtime) {
		return "", errors.New("supply a Linux runtime package path and an image tag in your registry")
	}
	if build.BuilderImage != "" && (build.Plan != "" || build.Artifacts != "") {
		return "", errors.New("choose automatic Wrapper preparation or supply a plan and artifacts")
	}
	if err := validateImageReference(build.BaseImage); err != nil {
		return "", fmt.Errorf("base image: %w", err)
	}
	runtime, err := InspectRuntimePackage(ctx, build.Runtime)
	if err != nil {
		return "", err
	}
	if runtime.Manifest.Platform.OS+"/"+runtime.Manifest.Platform.Arch != platform {
		return "", errors.New("the supplied Linux runtime is for another platform")
	}
	if err := requireColdStateContract(runtime.Manifest); err != nil {
		return "", err
	}
	if build.BuilderImage != "" {
		if err := build.prepareWrappers(ctx, instance, platform, work); err != nil {
			return "", err
		}
	}
	if !filepath.IsAbs(build.Plan) || !filepath.IsAbs(build.Artifacts) {
		return "", errors.New("supply a Linux build image or absolute paths for the Wrapper plan and artifacts")
	}
	plan, err := readColdFile(build.Plan, deployment.WrapperLimit)
	if err != nil {
		return "", fmt.Errorf("read the Wrapper plan: %w", err)
	}
	root, err := os.OpenRoot(instance.RootPath)
	if err != nil {
		return "", err
	}
	defer root.Close()
	sealed, err := deployment.Seal(bytes.NewReader(plan), build.Artifacts, func(context, wrapper string) (map[string]any, error) {
		return ReadDeploymentWrapperDefinition(root, context, wrapper)
	})
	if err != nil {
		return "", err
	}
	var inventory deployment.WrapperManifest
	if json.Unmarshal(sealed, &inventory) != nil || inventory.Platform != platform {
		return "", errors.New("the supplied Wrapper plan is for another platform")
	}
	manifestDirectory := filepath.Join(work, "wrapper-manifest")
	recipe := filepath.Join(work, "recipe")
	for _, directory := range []string{manifestDirectory, recipe} {
		if err := os.Mkdir(directory, 0o700); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(filepath.Join(manifestDirectory, "wrappers.json"), sealed, 0o600); err != nil {
		return "", err
	}
	for _, name := range []string{"Dockerfile", "prepared-entrypoint.sh"} {
		raw, err := deploy.Files.ReadFile(name)
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(recipe, name), raw, 0o600); err != nil {
			return "", err
		}
	}
	metadata := filepath.Join(work, "build-metadata.json")
	cmd := exec.CommandContext(ctx, "docker", "buildx", "build", "--platform", platform, "--push", "--tag", build.Tag,
		"--metadata-file", metadata, "--progress", "plain",
		"--build-arg", "BASE_IMAGE="+build.BaseImage,
		"--build-arg", "WRAPPER_MANIFEST_DIGEST="+deployment.Digest(sealed),
		"--build-context", "runtime-package="+runtime.Directory,
		"--build-context", "wrapper-artifacts="+build.Artifacts,
		"--build-context", "wrapper-manifest="+manifestDirectory, recipe)
	if _, err := commandOutput(cmd); err != nil {
		return "", fmt.Errorf("build and publish the prepared image: %w", err)
	}
	raw, err := readColdFile(metadata, 1<<20)
	if err != nil {
		return "", err
	}
	var result struct {
		Digest string `json:"containerimage.digest"`
	}
	if json.Unmarshal(raw, &result) != nil {
		return "", errors.New("Docker Buildx returned an unreadable image digest")
	}
	repository := build.Tag[:strings.LastIndex(build.Tag, ":")]
	image := repository + "@" + result.Digest
	return image, validateImageReference(image)
}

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
