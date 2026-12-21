/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"brique_engine/contracts/deployment"
	"brique_engine/launcher"
)

func runDeployment(args []string, stdout, stderr io.Writer, fail func(error) int) int {
	if len(args) != 0 && args[0] == "git" {
		return runDeploymentGit(args[1:], stdout, fail)
	}
	if len(args) != 0 && args[0] == "backup" {
		return runDeploymentBackup(args[1:], stdout, fail)
	}
	if len(args) != 0 && args[0] == "runtime" {
		return runDeploymentRuntime(args[1:], stdout, fail)
	}
	// retention prunes what the deployment no longer needs (deployment.json "retention"), after an ./admin backup,
	// runtime switch or git pull. A removal Docker or the file system refuses is reported, not fatal.
	if len(args) == 3 && args[0] == "retention" {
		report, err := launcher.ApplyDeploymentRetention(context.Background(), args[1], args[2], launcher.HostDocker)
		if err != nil {
			return fail(err)
		}
		for _, group := range []struct {
			label   string
			entries []string
		}{{"removed backup", report.Backups}, {"removed publication", report.Publications}, {"removed image", report.Images}, {"not removed", report.Warnings}} {
			for _, entry := range group.entries {
				fmt.Fprintf(stdout, "%s: %s\n", group.label, entry)
			}
		}
		return 0
	}
	if len(args) == 4 && args[0] == "record" {
		if err := launcher.RecordAdministration(args[1], args[2], args[3]); err != nil {
			return fail(err)
		}
		return 0
	}
	if len(args) == 2 && args[0] == "caddyfile" {
		file, err := openDeploymentDocument(args[1])
		if err != nil {
			return fail(err)
		}
		defer file.Close()
		manifest, err := deployment.ReadManifest(file)
		if err != nil {
			return fail(err)
		}
		config, err := deployment.Caddyfile(manifest.Web)
		if err != nil {
			return fail(err)
		}
		if _, err := io.WriteString(stdout, config); err != nil {
			return fail(err)
		}
		return 0
	}
	// prepare-wrappers runs inside the builder image of a deployment (deploy/Dockerfile.builder): it compiles and
	// prepares the Wrappers of the instance there and writes plan.json and wrapper-artifacts/ in the work directory.
	if len(args) == 4 && args[0] == "prepare-wrappers" {
		plan, artifacts, err := launcher.PrepareDeploymentWrappersHere(context.Background(), args[1], args[3], args[2],
			func(progress string) { _, _ = io.WriteString(stderr, launcher.BuildProgressLine(progress)) })
		if err != nil {
			return fail(err)
		}
		fmt.Fprintf(stdout, "%s\n%s\n", plan, artifacts)
		return 0
	}
	// set-fingerprint records the signing key a deployment pins, during its identity procedure (./admin identity
	// activate): the manifest is rewritten atomically and must stay valid.
	if len(args) == 3 && args[0] == "set-fingerprint" {
		if err := launcher.SetDeploymentFingerprint(args[1], args[2]); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "deployment signing key recorded")
		return 0
	}
	if len(args) == 4 && args[0] == "seal-wrappers" {
		return sealDeploymentWrappers(args[1], args[2], args[3], stdout, fail)
	}
	if len(args) == 5 && args[0] == "verify-wrappers" {
		file, err := openDeploymentDocument(args[1])
		if err != nil {
			return fail(err)
		}
		defer file.Close()
		if _, err := deployment.ReadPrepared(file, args[2], args[3], args[4]); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, "prepared wrapper files verified")
		return 0
	}
	if len(args) < 3 || args[0] != "validate" {
		fmt.Fprint(stderr, usage)
		return 2
	}
	jsonOutput, err := parseJSONFlag(args[3:], stderr)
	if err != nil {
		return 2
	}
	manifestFile, err := openDeploymentDocument(args[1])
	if err != nil {
		return fail(fmt.Errorf("deployment manifest: %w", err))
	}
	defer manifestFile.Close()
	wrapperFile, err := openDeploymentDocument(args[2])
	if err != nil {
		return fail(fmt.Errorf("wrapper manifest: %w", err))
	}
	defer wrapperFile.Close()
	manifest, wrappers, err := deployment.ReadBundle(manifestFile, wrapperFile)
	if err != nil {
		return fail(err)
	}
	if !jsonOutput {
		fmt.Fprintf(stdout, "%s\t%s\t%d wrappers\tmanifest valid\n", manifest.Alias, manifest.Runtime.Platform, len(wrappers.Wrappers))
		return 0
	}
	// Report only fields that are useful for comparing two validated bundles.
	return writeJSON(stdout, map[string]any{
		"alias": manifest.Alias, "platform": manifest.Runtime.Platform,
		"image_digest": manifest.Runtime.ImageDigest, "wrappers": len(wrappers.Wrappers),
	}, fail)
}

func sealDeploymentWrappers(instanceRoot, planPath, artifactDirectory string, stdout io.Writer, fail func(error) int) int {
	plan, err := openDeploymentDocument(planPath)
	if err != nil {
		return fail(err)
	}
	defer plan.Close()
	root, err := os.OpenRoot(instanceRoot)
	if err != nil {
		return fail(err)
	}
	defer root.Close()
	raw, err := deployment.Seal(plan, artifactDirectory, func(context, wrapper string) (map[string]any, error) {
		return launcher.ReadDeploymentWrapperDefinition(root, context, wrapper)
	})
	if err != nil {
		return fail(err)
	}
	if _, err := stdout.Write(raw); err != nil {
		return fail(err)
	}
	return 0
}

func openDeploymentDocument(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("manifest is unavailable")
	}
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		file.Close()
		return nil, errors.New("manifest changed while opening")
	}
	return file, nil
}
