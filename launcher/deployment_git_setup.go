/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
)

// Versioning a deployment with Git (engine/README.md, "Versioning a deployed instance with Git").

const deploymentGitPolicy = "admin-only-fast-forward"

// instanceGitRemote is the origin URL of the local instance directory when it is the top of a Git repository with
// an origin remote, and "" otherwise: such an instance is deployed on a branch of its own.
func instanceGitRemote(ctx context.Context, instanceDirectory string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	top, err := exec.CommandContext(ctx, "git", "-C", instanceDirectory, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return ""
	}
	actual, err := filepath.EvalSymlinks(instanceDirectory)
	if err != nil {
		return ""
	}
	if reported, err := filepath.EvalSymlinks(strings.TrimSpace(string(top))); err != nil || reported != actual {
		return ""
	}
	url, err := exec.CommandContext(ctx, "git", "-C", instanceDirectory, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(url))
}

// deploymentGitOrigin is the origin a deployment of the instance records, checked before anything is sent: the scp
// form becomes an ssh:// URL, a URL the server cannot use is refused (review F-03). "" when the instance has none.
func deploymentGitOrigin(ctx context.Context, instanceDirectory string) (string, error) {
	origin := instanceGitRemote(ctx, instanceDirectory)
	if origin == "" {
		return "", nil
	}
	normalized, err := deployment.NormalizeGitURL(origin)
	if err != nil {
		return "", fmt.Errorf("the instance's Git origin %q cannot be used by the server: %w", origin, err)
	}
	return normalized, nil
}

func deploymentGitBranch(alias string) string { return "instance/" + alias }

// skipGitHooks leaves out the hooks of the local repository: they would run on the server.
func skipGitHooks(file string, entry fs.DirEntry) bool {
	return entry.IsDir() && entry.Name() == "hooks" && filepath.Base(filepath.Dir(file)) == ".git"
}

// versionDeployedInstance runs on the destination, in the builder image: it gives the deployed copy a clean, minimal
// Git configuration, creates the deployment branch from the local HEAD, restores the tracked files the deployment
// does not carry, commits what the deployment changed or added, and creates git-stage/ and git-credential/.
const versionDeployedInstance = `set -eu
# $1 is the deployment directory (sshScript); the arguments follow.
stage=$2; builder=$3; branch=$4; alias=$5; url=$6
mkdir -m 700 -- "$stage/git-stage" "$stage/git-credential"
docker image inspect "$builder" >/dev/null 2>&1 || docker pull -q "$builder" >/dev/null
docker run --rm --user "$(id -u):$(id -g)" --network none -e HOME=/tmp \
  --mount "type=bind,src=$stage/instance,dst=/instance" --entrypoint /bin/sh "$builder" -ec '
cd /instance
format=$(git config --local --get extensions.objectformat || true)
rm -f .git/config
git config --local core.repositoryformatversion "$([ -n "$format" ] && echo 1 || echo 0)"
if [ -n "$format" ]; then git config --local extensions.objectformat "$format"; fi
git config --local core.bare false
git config --local core.filemode true
git config --local core.logallrefupdates true
git config --local remote.origin.url "$3"
git config --local remote.origin.fetch "+refs/heads/*:refs/remotes/origin/*"
git checkout -q -B "$1"
git ls-files -z --deleted | xargs -0 -r git checkout -q HEAD --
git add -A
if ! git diff --cached --quiet; then
  git -c user.name="Brique deployment" -c user.email="deployment@$2.invalid" commit -q -m "Deploy $2"
fi
git rev-parse HEAD' sh "$branch" "$alias" "$url" >&2
`

// buildGitImage runs on the destination once the deployment is installed: the Git administration image from
// deploy/Dockerfile.git-admin, on the definition's builder image, with the deployment's maintenance launcher. Its
// last line is its reference.
const buildGitImage = `set -eu
cd -- "$1"
builder=$2; alias=$3
context=$(mktemp -d "$1/.git-image.XXXXXX")
trap 'rm -rf -- "$context"' EXIT
mkdir -p "$context/bin"
cp -- host/brique-launcher "$context/bin/brique-launcher"
docker build -q -f deploy/Dockerfile.git-admin --build-arg GIT_BASE_IMAGE="$builder" \
  --build-context runtime-package="$context" -t "brique-local/$alias-git:build" deploy >&2
id=$(docker image inspect --format '{{.Id}}' "brique-local/$alias-git:build")
short=${id#sha256:}
short=$(printf '%.12s' "$short")
docker tag "brique-local/$alias-git:build" "brique-local/$alias-git:$short"
docker rmi "brique-local/$alias-git:build" >/dev/null
docker image inspect --format '{{range .RepoDigests}}{{println .}}{{end}}' "brique-local/$alias-git:$short" | grep "^brique-local/$alias-git@" | head -n 1
`

// gitManifest is the git section of a versioned deployment.
func gitManifest(url, alias string) *deployment.Git {
	return &deployment.Git{Remote: "origin", URL: url, Branch: deploymentGitBranch(alias), Policy: deploymentGitPolicy}
}

// prepareDeploymentGit versions the transferred copy in stage on its branch.
func prepareDeploymentGit(ctx context.Context, target deploymentTarget, stage string, instance Instance, request deployRequest) error {
	builder, err := definitionBuilderImage(instance)
	if err != nil {
		return err
	}
	if _, err := sshScript(ctx, target, nil, versionDeployedInstance, stage, builder, deploymentGitBranch(request.Alias), request.Alias, request.gitURL); err != nil {
		return fmt.Errorf("version the deployment with Git: %w", err)
	}
	return nil
}

// installDeploymentGitImage builds the Git administration image in the installed deployment and returns its reference.
func installDeploymentGitImage(ctx context.Context, target deploymentTarget, instance Instance, alias string) (string, error) {
	builder, err := definitionBuilderImage(instance)
	if err != nil {
		return "", err
	}
	raw, err := sshScript(ctx, target, nil, buildGitImage, builder, alias)
	if err != nil {
		return "", fmt.Errorf("build the Git administration image: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	reference := lines[len(lines)-1]
	if !strings.HasPrefix(reference, "brique-local/"+alias+"-git@sha256:") {
		return "", errors.New("the destination returned an unexpected Git image reference")
	}
	return reference, nil
}

func definitionBuilderImage(instance Instance) (string, error) {
	definition, err := deploymentDefinition(instance)
	if err != nil {
		return "", err
	}
	images, err := readDeploymentImages(definition)
	if err != nil {
		return "", err
	}
	return images.Images["builder"], nil
}
