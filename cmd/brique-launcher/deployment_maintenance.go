/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"brique_engine/contracts/deployment"
	"brique_engine/launcher"
)

func runDeploymentBackup(args []string, stdout io.Writer, fail func(error) int) int {
	switch {
	case len(args) == 2 && args[0] == "checkpoint":
		checkpoint, err := deploymentMaintenance.TakeColdCheckpoint(args[1])
		if err != nil {
			return fail(err)
		}
		return writeJSON(stdout, checkpoint, fail)
	case len(args) == 5 && args[0] == "create":
		archive, err := deploymentMaintenance.CreateColdBackup(args[1], args[2], args[3], args[4])
		if err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, archive)
		return 0
	case len(args) == 8 && args[0] == "restore" && args[7] == "--source-stopped":
		if err := deploymentMaintenance.RestoreColdBackup(args[1], args[2], args[3], args[4], args[5], args[6]); err != nil {
			return fail(err)
		}
		fmt.Fprintln(stdout, args[2])
		return 0
	}
	return fail(errors.New("invalid backup command; restore requires --source-stopped"))
}

func runDeploymentRuntime(args []string, stdout io.Writer, fail func(error) int) int {
	switch {
	case len(args) == 2 && args[0] == "selection":
		registry, err := (launcher.Store{Directory: filepath.Join(args[1], "launcher")}).List()
		if err != nil {
			return fail(err)
		}
		if len(registry.Instances) != 1 || registry.Instances[0].Prepared == nil {
			return fail(errors.New("launcher registry has no prepared deployment"))
		}
		selected := registry.Instances[0]
		desired := "stopped"
		if selected.Autostart {
			desired = "running"
		}
		fmt.Fprintln(stdout, desired, selected.PublicationID)
		return 0
	case len(args) == 2 && args[0] == "mark-stopped":
		if err := launcher.MarkPreparedStopped(args[1]); err != nil {
			return fail(err)
		}
		return 0
	case len(args) == 4 && args[0] == "check-image":
		manifest, err := launcher.ReadDeploymentFile(filepath.Join(args[1], "deployment.json"))
		if err != nil {
			return fail(err)
		}
		digest, err := deployment.ImageReferenceDigest(args[2])
		if err != nil || digest != manifest.Runtime.ImageDigest {
			return fail(errors.New("image digest differs from the installed deployment"))
		}
		if _, err := launcher.ReadDeploymentRuntime(args[3], manifest.Runtime); err != nil {
			return fail(err)
		}
		return 0
	case (len(args) == 7 && args[0] == "check") || (len(args) == 9 && args[0] == "stage"):
		transition, err := launcher.CheckRuntimeTransition(args[1], args[2], args[3], args[4], args[5], args[6])
		if err != nil {
			return fail(err)
		}
		if args[0] == "check" {
			return 0
		}
		if args[8] != "running" && args[8] != "stopped" {
			return fail(errors.New("invalid previous operating state"))
		}
		if err := deploymentMaintenance.StageRuntimeTransition(args[1], args[7], args[8] == "running", transition); err != nil {
			return fail(err)
		}
		return 0
	case len(args) == 2 && args[0] == "recover":
		transition, err := launcher.SelectPreviousRuntime(args[1])
		if err != nil {
			return fail(err)
		}
		if transition.WasRunning {
			fmt.Fprintln(stdout, "running")
		} else {
			fmt.Fprintln(stdout, "stopped")
		}
		return 0
	case len(args) == 2 && args[0] == "complete":
		if err := launcher.CompleteRuntimeTransition(args[1]); err != nil {
			return fail(err)
		}
		return 0
	case len(args) == 2 && args[0] == "status":
		transition, err := launcher.ReadRuntimeTransition(filepath.Join(args[1], "launcher"))
		if err != nil {
			return fail(err)
		}
		if transition != nil {
			return writeJSON(stdout, transition, fail)
		}
		manifest, err := launcher.ReadDeploymentFile(filepath.Join(args[1], "deployment.json"))
		if err != nil {
			return fail(err)
		}
		return writeJSON(stdout, manifest.Runtime, fail)
	default:
		return fail(errors.New("invalid deployment runtime command"))
	}
}
