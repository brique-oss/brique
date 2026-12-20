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
	"path/filepath"
	"runtime"

	"brique_engine/contracts/deployment"
	"brique_engine/launcher"
)

func runDeploymentGit(args []string, stdout io.Writer, fail func(error) int) int {
	if len(args) >= 2 && args[0] == "role" {
		return runGitRole(args[1:], stdout, fail)
	}
	var err error
	switch {
	case len(args) == 2 && args[0] == "check-host":
		err = deploymentMaintenance.CheckGitDeployment(args[1])
	case len(args) == 4 && args[0] == "check-publication":
		err = launcher.CheckGitPublication(args[1], args[2], args[3])
	case len(args) == 6 && args[0] == "begin":
		if args[5] != "running" && args[5] != "stopped" {
			return fail(errors.New("invalid previous operating state"))
		}
		err = deploymentMaintenance.BeginGitTransition(args[1], args[2], args[3], args[4], args[5] == "running")
	case len(args) == 3 && args[0] == "complete":
		err = launcher.CompleteGitTransition(args[1], args[2])
	case len(args) == 2 && args[0] == "recovery-selection":
		transition, err := launcher.GitRecoverySelection(args[1])
		if err != nil {
			return fail(err)
		}
		previous := "stopped"
		if transition.WasRunning {
			previous = "running"
		}
		fmt.Fprintln(stdout, previous, transition.PreviousPublicationID)
	default:
		return fail(errors.New("invalid deployment Git command"))
	}
	if err != nil {
		return fail(err)
	}
	return 0
}

func runGitRole(args []string, stdout io.Writer, fail func(error) int) int {
	manifest, err := launcher.ReadDeploymentFile(deployment.ContainerManifest)
	if err != nil {
		return fail(err)
	}
	if err := manifest.ValidateContainerSelection(runtime.GOOS+"/"+runtime.GOARCH, os.Getenv("BRIQUE_IMAGE"), os.Getenv("BRIQUE_DEPLOY_DIR")); err != nil {
		return fail(err)
	}
	role, err := launcher.NewGitRole(manifest, filepath.Dir(deployment.ContainerRoot),
		"/var/lib/brique/git-stage", "/var/lib/brique/git-credential", validateDeploymentPolicySource)
	if err != nil {
		return fail(err)
	}
	ctx := context.Background()
	switch {
	case len(args) == 1 && args[0] == "status":
		status, err := role.Status(ctx)
		if err != nil {
			return fail(err)
		}
		return writeJSON(stdout, status, fail)
	case len(args) == 1 && args[0] == "report":
		plan, err := role.PreparedPlan()
		if err != nil {
			return fail(err)
		}
		return writeJSON(stdout, plan, fail)
	case len(args) == 1 && args[0] == "prepare-pull":
		plan, err := role.PreparePull(ctx)
		if err != nil {
			return fail(err)
		}
		if plan.Before == plan.After {
			fmt.Fprintln(stdout, "current")
		} else {
			fmt.Fprintln(stdout, "candidate")
		}
	case len(args) == 1 && (args[0] == "apply-pull" || args[0] == "recover-pull"):
		if err := role.ApplyPull(ctx, args[0] == "recover-pull"); err != nil {
			return fail(err)
		}
	case len(args) == 1 && args[0] == "prepare-push":
		if _, err := role.PreparePush(ctx); err != nil {
			return fail(err)
		}
	case len(args) == 1 && args[0] == "publish":
		result, err := role.PublishBranch(ctx)
		if code := writeJSON(stdout, result, fail); code != 0 {
			return code
		}
		if err != nil {
			return fail(err)
		}
	case len(args) == 2 && args[0] == "push":
		result, err := role.Push(ctx, args[1])
		if code := writeJSON(stdout, result, fail); code != 0 {
			return code
		}
		if err != nil {
			return fail(err)
		}
	default:
		return fail(errors.New("invalid isolated Git operation"))
	}
	return 0
}
