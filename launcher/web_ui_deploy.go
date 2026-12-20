/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

var sshTargetPattern = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.-]*@)?[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

type deploymentTarget struct {
	Host      string `json:"host"`
	Directory string `json:"directory"`

	// pinned is the signing-key fingerprint a registered deployment must still pin: every script sent to it
	// checks it first (review F-02). Empty before registration.
	pinned string
}

type deploymentTargetReview struct {
	Source    string `json:"source"`
	RootPath  string `json:"root_path"`
	Host      string `json:"host"`
	Directory string `json:"directory"`
	Platform  string `json:"platform"`
	Compose   string `json:"compose"`
	// BuildDefault is where the instance's deploy/ definition builds the image; LocalDocker is the platform of this
	// computer's Docker, empty when it does not answer, so the form can offer building here.
	BuildDefault string `json:"build_default,omitempty"`
	LocalDocker  string `json:"local_docker,omitempty"`
}

// The target directory is checked before any uploading or provisioning is offered.
const deploymentTargetProbe = `set -eu
dir=$1
if [ -e "$dir" ] || [ -L "$dir" ]; then
    printf '%s\n' 'The deployment directory already exists. Choose a new directory for the first installation.' >&2
    exit 1
fi
parent=${dir%/*}
parent=${parent:-/}
if ! actual=$(CDPATH= cd -- "$parent" && pwd -P) || [ "$actual" != "$parent" ] || [ ! -w "$actual" ]; then
    printf '%s\n' 'Use a writable deployment parent directory with its canonical path.' >&2
    exit 1
fi
platform=$(docker info --format '{{.OSType}}/{{.Architecture}}')
case "$platform" in
    linux/x86_64|linux/amd64) platform=linux/amd64 ;;
    linux/aarch64|linux/arm64) platform=linux/arm64 ;;
    *) printf 'Unsupported Docker platform: %s\n' "$platform" >&2; exit 1 ;;
esac
case "$(docker info --format '{{json .DriverStatus}}')" in
    *io.containerd.snapshotter*) ;;
    *) printf '%s\n' 'Use the containerd image store on the destination Docker (the default since Docker 29): the deployment image is built there and named by its digest.' >&2; exit 1 ;;
esac
compose=$(docker compose version --short)
printf '%s\n%s\n' "$platform" "$compose"
`

func (ui *WebUI) reviewDeploymentTarget(r *http.Request) (any, int, error) {
	var request struct {
		deploymentTarget
		// Alias names the default directory, ~/brique/<alias> of the SSH account, when Directory is empty.
		Alias string `json:"alias,omitempty"`
	}
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	target := request.deploymentTarget
	if target.Directory == "" {
		if !composeProject.MatchString(request.Alias) || len(request.Alias) > 48 {
			return nil, http.StatusBadRequest, errors.New("enter the remote instance name: lowercase letters, digits, hyphens or underscores")
		}
		directory, err := defaultDeploymentDirectory(r.Context(), target.Host, request.Alias)
		if err != nil {
			return nil, http.StatusBadGateway, err
		}
		target.Directory = directory
	}
	if err := target.validate(); err != nil {
		return nil, http.StatusBadRequest, err
	}
	instance, err := ui.options.Store.Get(r.PathValue("alias"))
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	if instance.Prepared != nil {
		return nil, http.StatusConflict, errors.New("select the editable local source for this deployment")
	}
	if err := verifyRegisteredObjects(instance); err != nil {
		return nil, http.StatusConflict, err
	}
	review, err := probeDeployment(r.Context(), target)
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	review.Source, review.RootPath = instance.Alias, instance.RootPath
	review.BuildDefault = buildOnDestination
	if definition, err := deploymentDefinition(instance); err == nil {
		if images, err := readDeploymentImages(definition); err == nil {
			review.BuildDefault = images.buildOn("")
		}
	}
	review.LocalDocker = localDocker(r.Context())
	return review, 0, nil
}

// defaultDeploymentDirectory is ~/brique/<alias> in the home of the SSH account, read on the destination.
func defaultDeploymentDirectory(parent context.Context, host, alias string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	// sshScript wants a valid target; the directory argument is not used by this script.
	raw, err := sshScript(ctx, deploymentTarget{Host: host, Directory: "/tmp"}, nil, `set -eu; home=$(CDPATH= cd -- "$HOME" && pwd -P); mkdir -p -m 700 -- "$home/brique"; printf '%s\n' "$home/brique/$2"`, alias)
	if err != nil {
		return "", fmt.Errorf("check the destination: %w", err)
	}
	return strings.TrimSpace(string(raw)), nil
}

func (target deploymentTarget) validate() error {
	if !sshTargetPattern.MatchString(target.Host) || len(target.Host) > 255 {
		return errors.New("enter an SSH alias or user@hostname")
	}
	if !path.IsAbs(target.Directory) || target.Directory == "/" || path.Clean(target.Directory) != target.Directory ||
		strings.ContainsAny(target.Directory, "\\\r\n\x00,:") {
		return errors.New("enter an absolute Linux path for the deployment directory")
	}
	return nil
}

func probeDeployment(parent context.Context, target deploymentTarget) (deploymentTargetReview, error) {
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	raw, err := sshScript(ctx, target, nil, deploymentTargetProbe)
	if err != nil {
		if ctx.Err() != nil {
			return deploymentTargetReview{}, errors.New("the SSH destination check timed out")
		}
		return deploymentTargetReview{}, fmt.Errorf("check the destination: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 || (lines[0] != "linux/amd64" && lines[0] != "linux/arm64") || strings.TrimSpace(lines[1]) == "" {
		return deploymentTargetReview{}, errors.New("the SSH destination returned an unexpected Docker configuration")
	}
	return deploymentTargetReview{Host: target.Host, Directory: target.Directory, Platform: lines[0], Compose: lines[1]}, nil
}
