/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/platform/protectedfile"
)

const remoteRegistryFile = "registry/remote-deployments.json"

type remoteDeployment struct {
	ID string `json:"id"`
	deploymentTarget
	Alias       string `json:"alias"`
	Fingerprint string `json:"fingerprint"`
	WebURL      string `json:"web_url,omitempty"`
	// Source is the local instance it was deployed from, whose Web UI publication Publish sends.
	Source string `json:"source,omitempty"`
}

func (s Store) remotes(update func(*[]remoteDeployment) error) ([]remoteDeployment, error) {
	var entries []remoteDeployment
	err := s.withLock(func(_ *Registry) error {
		root, err := filepath.Abs(s.Directory)
		if err != nil {
			return err
		}
		entries, err = readRemoteDeployments(root)
		if err != nil {
			return err
		}
		if update == nil {
			return nil
		}
		if err := update(&entries); err != nil {
			return err
		}
		return writeRemoteDeployments(root, entries)
	})
	return entries, err
}

func readRemoteDeployments(root string) ([]remoteDeployment, error) {
	entries := []remoteDeployment{}
	if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(remoteRegistryFile))); errors.Is(err, os.ErrNotExist) {
		return entries, nil
	} else if err != nil {
		return nil, err
	}
	raw, err := protectedfile.ReadProtectedFile(root, remoteRegistryFile, protectedfile.ProtectedFileOptions{MaxBytes: maxRegistryBytes})
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("invalid remote deployments: %w", err)
	}
	return entries, nil
}

func writeRemoteDeployments(root string, entries []remoteDeployment) error {
	out, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return protectedfile.WriteProtectedFile(root, remoteRegistryFile, append(out, '\n'), 0o600)
}

func (s Store) remote(id string) (remoteDeployment, error) {
	all, err := s.remotes(nil)
	if err != nil {
		return remoteDeployment{}, err
	}
	for _, entry := range all {
		if entry.ID == id {
			return entry, nil
		}
	}
	return remoteDeployment{}, errors.New("remote deployment not found")
}

// rememberRemote adds a deployment to the Remote list. A fresh installation replaces an entry left for the same SSH
// directory, which can only be stale since an installation writes a directory that did not exist; registering an
// existing deployment refuses another identity there.
func (s Store) rememberRemote(target deploymentTarget, manifest deployment.Manifest, fresh bool, source string) (remoteDeployment, error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return remoteDeployment{}, err
	}
	entry := remoteDeployment{ID: hex.EncodeToString(token[:]), deploymentTarget: target, Alias: manifest.Alias, Fingerprint: manifest.ExpectedPublicKeyFingerprint, Source: source}
	if manifest.Web != nil {
		entry.WebURL = manifest.Web.PublicOrigin
	}
	_, err := s.remotes(func(entries *[]remoteDeployment) error {
		for index, existing := range *entries {
			if existing.deploymentTarget == target {
				if fresh {
					(*entries)[index] = entry
					return nil
				}
				if existing.Fingerprint != entry.Fingerprint {
					return errors.New("another identity is already registered for this SSH directory")
				}
				entry = existing
				return nil
			}
		}
		*entries = append(*entries, entry)
		return nil
	})
	return entry, err
}

func shellArgument(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func sshScript(ctx context.Context, target deploymentTarget, input io.Reader, script string, args ...string) ([]byte, error) {
	if err := target.validate(); err != nil {
		return nil, err
	}
	command := deploymentSSHCommand(script, target.Directory, args...)
	cmd := exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3", "--", target.Host, command)
	cmd.Stdin = input
	cmd.WaitDelay = 2 * time.Second
	return commandOutput(cmd)
}

func deploymentSSHCommand(script, directory string, args ...string) string {
	command := "sh -c " + shellArgument(script) + " sh " + shellArgument(directory)
	for _, arg := range args {
		command += " " + shellArgument(arg)
	}
	return command
}

type deploymentOutput struct {
	bytes []byte
	limit int
}

func (output *deploymentOutput) Write(value []byte) (int, error) {
	if len(value) >= output.limit {
		output.bytes = append(output.bytes[:0], value[len(value)-output.limit:]...)
	} else {
		if excess := len(output.bytes) + len(value) - output.limit; excess > 0 {
			copy(output.bytes, output.bytes[excess:])
			output.bytes = output.bytes[:len(output.bytes)-excess]
		}
		output.bytes = append(output.bytes, value...)
	}
	return len(value), nil
}

func commandOutput(cmd *exec.Cmd) ([]byte, error) {
	stdout := deploymentOutput{limit: maxRuntimeManifest + 128}
	stderr := deploymentOutput{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(string(stderr.bytes))
		if detail == "" {
			detail = strings.TrimSpace(string(stdout.bytes))
		}
		if detail == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%s: %w", detail, err)
	}
	return stdout.bytes, nil
}

const readRemoteDeployment = `set -eu
cd -- "$1"
test "$(pwd -P)" = "$1"
test -f deployment.json
test ! -L deployment.json
test -x ./admin
test ! -L ./admin
cat deployment.json
`

func remoteManifest(ctx context.Context, target deploymentTarget) (deployment.Manifest, error) {
	raw, err := sshScript(ctx, target, nil, readRemoteDeployment)
	if err != nil {
		return deployment.Manifest{}, fmt.Errorf("read the remote deployment and its admin entry point: %w", err)
	}
	manifest, err := deployment.ReadManifest(bytes.NewReader(raw))
	if err != nil {
		return deployment.Manifest{}, err
	}
	if manifest.Paths.Instance != path.Join(target.Directory, "instance") ||
		manifest.Paths.Security != path.Join(target.Directory, "machine") {
		return deployment.Manifest{}, errors.New("the manifest does not describe this deployment directory")
	}
	return manifest, nil
}

const remoteAdminScript = `set -eu
dir=$1
fingerprint=$2
shift 2
cd -- "$dir"
test "$(pwd -P)" = "$dir"
test -f deployment.json
test ! -L deployment.json
test -x ./admin
test ! -L ./admin
# Check the pinned deployment identity before forwarding any input to BriqueSec.
if ! grep -Eq '"expected_public_key_fingerprint"[[:space:]]*:[[:space:]]*"'"$fingerprint"'"' deployment.json; then
  echo "the deployment pins a signing key other than the one this Launcher registered: if it was rotated elsewhere, forget it and add it again" >&2
  exit 1
fi
exec ./admin "$@"
`

func (entry remoteDeployment) admin(ctx context.Context, input io.Reader, args ...string) (string, error) {
	// The fingerprint alphabet excludes shell and regular-expression metacharacters.
	if !remoteFingerprint.MatchString(entry.Fingerprint) {
		return "", errors.New("invalid remote identity")
	}
	raw, err := sshScript(ctx, entry.deploymentTarget, input, remoteAdminScript, append([]string{entry.Fingerprint}, args...)...)
	return strings.TrimSpace(string(raw)), err
}

func (ui *WebUI) registerRemote(r *http.Request) (any, int, error) {
	var target deploymentTarget
	if err := decodeWebUIBody(r, &target); err != nil {
		return nil, http.StatusBadRequest, err
	}
	if err := target.validate(); err != nil {
		return nil, http.StatusBadRequest, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	manifest, err := remoteManifest(ctx, target)
	if err != nil {
		return nil, 0, err
	}
	entry, err := ui.options.Store.rememberRemote(target, manifest, false, "")
	return entry, 0, err
}

func (ui *WebUI) remoteAction(r *http.Request) (any, int, error) {
	entry, err := ui.options.Store.remote(r.PathValue("remote"))
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	action := r.PathValue("action")
	if action == "update" {
		return ui.remoteUpdate(r, entry)
	}
	if action == "remove" && r.Method == http.MethodPost {
		return ui.remoteRemove(r, entry)
	}
	if action == "backup" {
		return ui.remoteBackup(r, entry)
	}
	if action == "publish" {
		return ui.remotePublish(r, entry)
	}
	if action != "status" && action != "logs" && action != "start" && action != "stop" && action != "restart" {
		return nil, http.StatusBadRequest, errors.New("unknown remote operation")
	}
	if r.Method == http.MethodGet && action != "status" && action != "logs" {
		return nil, http.StatusMethodNotAllowed, errors.New("use POST to change the remote runtime")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	out, err := entry.admin(ctx, nil, action)
	if err != nil {
		return nil, 0, err
	}
	if action == "logs" {
		return map[string]string{"output": out}, 0, nil
	}
	var status Status
	if json.Unmarshal([]byte(out), &status) != nil || status.Alias != entry.Alias || status.State == "" {
		return nil, 0, errors.New("remote administration returned an invalid runtime state")
	}
	status.WebURL = entry.WebURL
	return status, 0, nil
}

// remoteModels is the Models of a deployment: read and write (GET and PUT on models), restart and probe (POST on
// models/restart and models/probe), run by the launcher in its container through ./admin models.
func (ui *WebUI) remoteModels(r *http.Request) (any, int, error) {
	entry, err := ui.options.Store.remote(r.PathValue("remote"))
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	operation := r.PathValue("operation")
	switch {
	case operation == "" && r.Method == http.MethodGet:
		operation = "read"
	case operation == "" && r.Method == http.MethodPut:
		operation = "write"
	case (operation == "restart" || operation == "probe") && r.Method == http.MethodPost:
	default:
		return nil, http.StatusBadRequest, errors.New("unknown models operation")
	}
	var input []byte
	if operation != "read" {
		if input, err = io.ReadAll(io.LimitReader(r.Body, 1<<20)); err != nil {
			return nil, http.StatusBadRequest, err
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
	defer cancel()
	output, err := entry.admin(ctx, bytes.NewReader(input), "models", operation)
	if err != nil {
		return nil, 0, err
	}
	var answer map[string]any
	if json.Unmarshal([]byte(strings.TrimSpace(output)), &answer) != nil {
		return nil, 0, errors.New("the remote instance returned an unreadable answer")
	}
	if message, failed := answer["error"].(string); failed {
		return nil, http.StatusConflict, errors.New(message)
	}
	return json.RawMessage(strings.TrimSpace(output)), 0, nil
}

// forgetRemote removes a deployment from the Remote list; the server is not touched.
// adoptRemoteFingerprint records the signing key a deployment pins after this Launcher rotated it: only when the
// registered key is still the previous one and the installed deployment.json names the new one.
func (s Store) adoptRemoteFingerprint(ctx context.Context, entry remoteDeployment, keyID string) (remoteDeployment, error) {
	manifest, err := remoteManifest(ctx, entry.deploymentTarget)
	if err != nil {
		return remoteDeployment{}, err
	}
	if manifest.ExpectedPublicKeyFingerprint != keyID {
		return remoteDeployment{}, errors.New("the deployment does not pin the activated key")
	}
	_, err = s.remotes(func(entries *[]remoteDeployment) error {
		for index, existing := range *entries {
			if existing.ID == entry.ID {
				if existing.Fingerprint != entry.Fingerprint {
					return errors.New("the registered identity of this deployment changed meanwhile")
				}
				(*entries)[index].Fingerprint = keyID
				entry = (*entries)[index]
				return nil
			}
		}
		return errors.New("unknown remote deployment")
	})
	return entry, err
}

func (s Store) forgetRemote(id string) error {
	_, err := s.remotes(func(entries *[]remoteDeployment) error {
		for index, existing := range *entries {
			if existing.ID == id {
				*entries = append((*entries)[:index], (*entries)[index+1:]...)
				return nil
			}
		}
		return errors.New("no such remote deployment")
	})
	return err
}

// removeRemoteDeployment stops the containers of a deployment, deletes its directory on the server and forgets it.
// Its images stay in the server's Docker.
const removeRemoteDeployment = `set -eu
cd -- "$1"
test -f deployment.json && test -x admin
project=$(sed -n "s/^export BRIQUE_PROJECT='\\(.*\\)'$/\\1/p" admin)
./admin stop >/dev/null 2>&1 || true
if [ -n "$project" ]; then
    docker ps -aq --filter "label=com.docker.compose.project=$project" | xargs -r docker rm -f >/dev/null
fi
cd /
rm -rf -- "$1"
`

func (ui *WebUI) remoteRemove(r *http.Request, entry remoteDeployment) (any, int, error) {
	var request struct {
		DeleteFromServer bool `json:"delete_from_server"`
	}
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	if request.DeleteFromServer {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		if _, err := sshScript(ctx, entry.deploymentTarget, nil, removeRemoteDeployment); err != nil {
			return nil, 0, fmt.Errorf("remove the deployment from the server: %w", err)
		}
	}
	if err := ui.options.Store.forgetRemote(entry.ID); err != nil {
		return nil, 0, err
	}
	return map[string]bool{"removed": request.DeleteFromServer, "forgotten": true}, 0, nil
}
