/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"archive/tar"
	"brique_engine/deploy"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/platform/filesystem"
)

// Updating a deployed instance (engine/README.md, "Updating a deployed instance"): a new image built from the instance
// as it is on the server, with its deploy/ definition and this launcher's Linux runtime, then ./admin runtime switch,
// which backs up, switches and returns to the previous image when the new one does not become ready.

const updateJobPrefix = "remote:"

func (ui *WebUI) remoteUpdate(r *http.Request, entry remoteDeployment) (any, int, error) {
	key := updateJobPrefix + entry.ID
	ui.deploymentMu.Lock()
	defer ui.deploymentMu.Unlock()
	if r.Method == http.MethodGet {
		return ui.deployments[key], 0, nil
	}
	for _, current := range ui.deployments {
		if current.Running {
			return nil, http.StatusConflict, inProgress("a deployment or an update is already running")
		}
	}
	job := deployJob{Target: &entry.deploymentTarget, Step: "Reading the installed deployment", Running: true}
	ui.deployments[key] = job
	go func() {
		ctx, cancel := context.WithTimeout(ui.workspaceContext, 60*time.Minute)
		defer cancel()
		update := func(step string) {
			job.advance(step)
			ui.deploymentMu.Lock()
			ui.deployments[key] = job
			ui.deploymentMu.Unlock()
		}
		defer func() { job.Running = false; update(job.Step) }()
		result, err := updateRemoteDeployment(ctx, entry, update)
		if err != nil {
			job.Error = err.Error()
			return
		}
		update(result)
	}()
	return job, 0, nil
}

// updateRemoteDeployment moves a deployment to this launcher's runtime. It returns the final step to show.
func updateRemoteDeployment(ctx context.Context, entry remoteDeployment, step func(string)) (string, error) {
	target := entry.target()
	raw, err := sshScript(ctx, target, nil, `set -eu; cat -- "$1/deployment.json"`)
	if err != nil {
		return "", fmt.Errorf("read the installed deployment: %w", err)
	}
	var current map[string]any
	var installed deployment.Manifest
	if json.Unmarshal(raw, &current) != nil || json.Unmarshal(raw, &installed) != nil {
		return "", errors.New("the installed deployment.json is unreadable")
	}
	platform := installed.Runtime.Platform
	runtimeDirectory, err := deploymentRuntime(platform)
	if err != nil {
		return "", err
	}
	carried, err := readRuntimeManifest(runtimeDirectory)
	if err != nil {
		return "", err
	}
	if carried.Provenance.VCSRevision == installed.Runtime.Commit && !carried.Provenance.VCSModified {
		return "Already up to date: this launcher's Brique version is the one installed", nil
	}

	definition, cleanup, err := serverDeploymentDefinition(ctx, target)
	if err != nil {
		return "", err
	}
	defer cleanup()
	images, err := readDeploymentImages(definition)
	if err != nil {
		return "", err
	}
	// The deployment directory is the stage: its instance/ is what the image is built from, and build/ is removed
	// by the build script once the image exists.
	if _, err := sshScript(ctx, target, nil, `set -eu; rm -rf -- "$1/build"`); err != nil {
		return "", err
	}
	// The Wrappers of the installed image stay as they are: only the runtime changes (runtime switch contract).
	installedImage := "brique-local/" + entry.Alias + "@" + installed.Runtime.ImageDigest
	if _, err := sshScript(ctx, target, nil, `set -eu; docker image inspect "$2" >/dev/null`, installedImage); err != nil {
		return "", fmt.Errorf("the installed image %s is not in the server's Docker: deploy the instance again", installedImage)
	}
	if err := sendBuildContext(ctx, target, target.Directory, runtimeDirectory, definition, step); err != nil {
		return "", err
	}
	const building = "Building the image of the new runtime with the installed Wrappers"
	step(building)
	output, err := sshScriptReporting(ctx, target, func(progress string) { step(building + " · " + progress) }, rebuildRuntimeImage, target.Directory, platform, entry.Alias, images.Images["base"], installedImage,
		deploymentProject(entry.Alias, target.Directory))
	if err != nil {
		return "", fmt.Errorf("build the updated image: %w", err)
	}
	lines := strings.Split(strings.TrimSpace(string(output)), "\n")
	image := lines[len(lines)-1]
	if !localImageReference.MatchString(image) {
		return "", errors.New("the destination returned an unexpected image reference")
	}
	step("Checking the new image on the SSH host")
	runtimeInfo, wrapperDigest, err := remoteImage(ctx, deployRequest{deploymentTarget: target, Image: image, Platform: platform})
	if err != nil {
		return "", err
	}
	imageDigest, err := deployment.ImageReferenceDigest(image)
	if err != nil {
		return "", err
	}
	runtimeSection, _ := current["runtime"].(map[string]any)
	if runtimeSection == nil {
		return "", errors.New("the installed deployment.json has no runtime section")
	}
	runtimeSection["commit"] = runtimeInfo.Provenance.VCSRevision
	runtimeSection["image_digest"] = imageDigest
	runtimeSection["wrapper_manifest_digest"] = wrapperDigest
	candidate, err := json.MarshalIndent(current, "", "  ")
	if err != nil {
		return "", err
	}
	var check deployment.Manifest
	if err := json.Unmarshal(candidate, &check); err != nil {
		return "", err
	}
	if err := check.Validate(); err != nil {
		return "", fmt.Errorf("the candidate deployment.json is invalid: %w", err)
	}

	step("Installing the maintenance launcher and the administration scripts of this version")
	// The tooling in place is kept until the switch succeeds: a failure before it, or a return to the previous image,
	// puts it back (review F-09).
	if err := keepPreviousTooling(ctx, target); err != nil {
		return "", err
	}
	switched := false
	defer func() {
		if !switched {
			restorePreviousTooling(ctx, target)
		}
	}()
	if err := installHostLauncher(ctx, target, runtimeDirectory); err != nil {
		return "", err
	}
	if err := refreshDeploymentTooling(ctx, target); err != nil {
		return "", err
	}
	// The proxy configuration follows this version (TLS 1.3 only, D55): written by the maintenance launcher just
	// installed, from the deployment's own web section, and read when the switch recreates the proxy.
	if installed.Web != nil {
		if _, err := sshScript(ctx, target, nil, `set -eu
cd -- "$1"
umask 077
host/brique-launcher deployment caddyfile deployment.json > proxy/Caddyfile.new
test -s proxy/Caddyfile.new
mv -f proxy/Caddyfile.new proxy/Caddyfile
`); err != nil {
			return "", fmt.Errorf("write the proxy configuration of this version: %w", err)
		}
	}
	if _, err := sshScript(ctx, target, bytes.NewReader(append(candidate, '\n')),
		`set -eu; umask 077; cat > "$1/.candidate-deployment.json"`); err != nil {
		return "", fmt.Errorf("write the candidate deployment.json: %w", err)
	}
	step("Switching to the new image (backup, stop, switch, start; the previous image comes back if it fails)")
	_, err = sshScript(ctx, target, nil, `set -eu
cd -- "$1"
status=0
BRIQUE_HOST_LAUNCHER="$1/host/brique-launcher" ./admin runtime switch "$2" "$1/.candidate-deployment.json" >&2 || status=$?
rm -f -- "$1/.candidate-deployment.json"
exit "$status"
`, image)
	if err != nil {
		return "", fmt.Errorf("switch the runtime: %w", err)
	}
	switched = true
	return "Updated to " + shortCommit(runtimeInfo.Provenance.VCSRevision), nil
}

func shortCommit(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}

func readRuntimeManifest(directory string) (RuntimeManifest, error) {
	raw, err := readColdFile(filepath.Join(directory, RuntimeManifestName), 4<<20)
	if err != nil {
		return RuntimeManifest{}, err
	}
	var manifest RuntimeManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return RuntimeManifest{}, errors.New("the carried runtime manifest is unreadable")
	}
	return manifest, nil
}

// serverDeploymentDefinition copies the deployed instance's deploy/ definition here. A deployment made before the
// definition was carried uses the template one of this launcher.
func serverDeploymentDefinition(ctx context.Context, target deploymentTarget) (string, func(), error) {
	directory, err := os.MkdirTemp("", "brique-definition-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { os.RemoveAll(directory) }
	// The definition comes as a tar archive, written whole to a file: it has no size bound (review F-17).
	archive, err := os.Create(filepath.Join(directory, ".definition.tar"))
	if err != nil {
		cleanup()
		return "", nil, err
	}
	defer archive.Close()
	if err := sshScriptTo(ctx, target, archive, `set -eu
if [ -f "$1/instance/deploy/images.json" ]; then tar -C "$1/instance" -cf - deploy; fi`); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("read the deployed definition: %w", err)
	}
	if size, err := archive.Seek(0, io.SeekEnd); err != nil || size == 0 {
		cleanup()
		if err != nil {
			return "", nil, err
		}
		definition, err := deploymentDefinition(Instance{})
		return definition, func() {}, err
	}
	if _, err := archive.Seek(0, io.SeekStart); err != nil {
		cleanup()
		return "", nil, err
	}
	extract := exec.CommandContext(ctx, "tar", "-x", "-f", "-", "-C", directory)
	extract.Stdin = archive
	if _, err := commandOutput(extract); err != nil {
		cleanup()
		return "", nil, fmt.Errorf("read the deployed definition: %w", err)
	}
	return filepath.Join(directory, "deploy"), cleanup, nil
}

// The tooling of a deployment before an Update (review F-09): deploy/, proxy/Caddyfile and host/brique-launcher are
// copied to .tooling-previous before the new ones are written. ./admin runtime switch forgets the copy once the new
// image runs, and runtime recover puts it back with the previous image; the Launcher puts it back itself when the
// Update stops before a transition was staged. restore_previous_tooling of deploy/brique-maintenance.sh is the one
// implementation of the restore, read here from the scripts this Launcher carries.
func keepPreviousTooling(ctx context.Context, target deploymentTarget) error {
	restore, err := toolingRestoreFunction()
	if err != nil {
		return err
	}
	if _, err := sshScript(ctx, target, nil, `set -eu
cd -- "$1"
BRIQUE_DEPLOY_DIR=$(pwd -P)
umask 077
if [ -e launcher/runtime-transition.json ] || [ -L launcher/runtime-transition.json ]; then
  echo "A runtime transition is pending: recover it before updating" >&2
  exit 1
fi
`+restore+`
# A copy left by an Update that stopped before its switch is the tooling of the image that runs: put it back first.
restore_previous_tooling all
rm -rf -- .tooling-previous.new
mkdir -p .tooling-previous.new/deploy .tooling-previous.new/proxy .tooling-previous.new/host
for file in deploy/*; do
  if [ -f "$file" ]; then cp -p -- "$file" .tooling-previous.new/deploy/; fi
done
if [ -f proxy/Caddyfile ]; then cp -p -- proxy/Caddyfile .tooling-previous.new/proxy/; fi
if [ -f host/brique-launcher ]; then cp -p -- host/brique-launcher .tooling-previous.new/host/; fi
mv -- .tooling-previous.new .tooling-previous
`); err != nil {
		return fmt.Errorf("keep the tooling in place: %w", err)
	}
	return nil
}

// restorePreviousTooling puts back the tooling kept by keepPreviousTooling, unless a runtime transition is pending:
// its recovery puts it back with the previous image. It runs after a failure, so it gets its own time budget.
func restorePreviousTooling(ctx context.Context, target deploymentTarget) {
	restore, err := toolingRestoreFunction()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	_, _ = sshScript(ctx, target, nil, `set -eu
cd -- "$1"
BRIQUE_DEPLOY_DIR=$(pwd -P)
if [ -e launcher/runtime-transition.json ] || [ -L launcher/runtime-transition.json ]; then exit 0; fi
`+restore+`
restore_previous_tooling all
`)
}

// toolingRestoreFunction is the text of restore_previous_tooling in the carried deploy/brique-maintenance.sh.
func toolingRestoreFunction() (string, error) {
	raw, err := deploy.Files.ReadFile("brique-maintenance.sh")
	if err != nil {
		return "", err
	}
	text := string(raw)
	start := strings.Index(text, "\nrestore_previous_tooling() {\n")
	if start < 0 {
		return "", errors.New("the carried maintenance script has no restore_previous_tooling")
	}
	end := strings.Index(text[start:], "\n}\n")
	if end < 0 {
		return "", errors.New("the carried restore_previous_tooling is not closed")
	}
	return text[start+1 : start+end+3], nil
}

// installHostLauncher puts the Linux launcher of the carried runtime at host/brique-launcher of the deployment, the
// native launcher ./admin uses for backups and runtime switches.
func installHostLauncher(ctx context.Context, target deploymentTarget, runtimeDirectory string) error {
	file, err := os.Open(filepath.Join(runtimeDirectory, "bin", "brique-launcher"))
	if err != nil {
		return fmt.Errorf("the carried runtime has no Linux launcher: %w", err)
	}
	defer file.Close()
	_, err = sshScript(ctx, target, io.Reader(file), `set -eu
mkdir -p -m 700 -- "$1/host"
cat > "$1/host/brique-launcher.new"
chmod 700 "$1/host/brique-launcher.new"
mv -f -- "$1/host/brique-launcher.new" "$1/host/brique-launcher"
`)
	if err != nil {
		return fmt.Errorf("install the maintenance launcher: %w", err)
	}
	return nil
}

// SetDeploymentFingerprint records keyID as the signing key the deployment at manifestPath pins. Every other field
// is kept; the result must be a valid manifest, written atomically with mode 0600.
func SetDeploymentFingerprint(manifestPath, keyID string) error {
	if !strings.HasPrefix(keyID, "bk1_") || strings.ContainsAny(keyID, " \t\r\n/") || len(keyID) > 128 {
		return errors.New("enter the identifier of the activated signing key (bk1_…)")
	}
	raw, err := readColdFile(manifestPath, 1<<20)
	if err != nil {
		return err
	}
	var document map[string]any
	if err := json.Unmarshal(raw, &document); err != nil {
		return errors.New("deployment.json is unreadable")
	}
	document["expected_public_key_fingerprint"] = keyID
	content, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return err
	}
	manifest, err := deployment.ReadManifest(bytes.NewReader(content))
	if err != nil {
		return err
	}
	if err := manifest.Validate(); err != nil {
		return err
	}
	if err := filesystem.WriteFileAtomic(manifestPath, append(content, '\n'), 0o600); err != nil {
		return err
	}
	// The launcher in the container keeps the deployment it booted with in its registry, passes its pin to the
	// engine and compares it with deployment.json at each boot: record the pin there too. It reads the registry at
	// each start, so the next start of the engine uses the new key.
	store := Store{Directory: filepath.Join(filepath.Dir(manifestPath), "launcher")}
	return store.withLock(func(registry *Registry) error {
		changed := false
		for index := range registry.Instances {
			if prepared := registry.Instances[index].Prepared; prepared != nil && prepared.Manifest.ExpectedPublicKeyFingerprint != keyID {
				prepared.Manifest.ExpectedPublicKeyFingerprint = keyID
				changed = true
			}
		}
		if !changed {
			return nil
		}
		registry.Revision++
		return store.write(*registry)
	})
}

// refreshDeploymentTooling replaces the administration scripts and recipes of a deployment (its deploy/ directory)
// with this launcher's, which are the contract it administers deployments through. Each file is replaced atomically.
func refreshDeploymentTooling(ctx context.Context, target deploymentTarget) error {
	produce := func(writer io.Writer) error {
		archive := tar.NewWriter(writer)
		files, err := fs.ReadDir(deploy.Files, ".")
		for _, entry := range files {
			if err != nil {
				break
			}
			var raw []byte
			if raw, err = deploy.Files.ReadFile(entry.Name()); err == nil {
				if err = archive.WriteHeader(&tar.Header{Name: entry.Name(), Mode: 0o700, Size: int64(len(raw)), Typeflag: tar.TypeReg, ModTime: time.Now()}); err == nil {
					_, err = archive.Write(raw)
				}
			}
		}
		return errors.Join(err, archive.Close())
	}
	if err := sshPipe(ctx, target, produce, `set -eu
stage=$(mktemp -d "$1/.deploy-tooling.XXXXXX")
trap 'rm -rf -- "$stage"' EXIT
tar -xf - -C "$stage" --no-same-owner
for file in "$stage"/*; do
  mv -f -- "$file" "$1/deploy/$(basename -- "$file")"
done
`); err != nil {
		return fmt.Errorf("refresh the administration scripts: %w", err)
	}
	return nil
}
