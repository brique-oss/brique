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
	cmd, err := sshCommand(ctx, target, input, script, args...)
	if err != nil {
		return nil, err
	}
	return commandOutput(cmd)
}

// sshScriptTo runs script like sshScript but writes its whole standard output to output, unbounded: for data, which a
// bounded answer would cut without a word (review F-17).
func sshScriptTo(ctx context.Context, target deploymentTarget, output io.Writer, script string, args ...string) error {
	cmd, err := sshCommand(ctx, target, nil, script, args...)
	if err != nil {
		return err
	}
	stderr := deploymentOutput{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = output, &stderr
	if err := cmd.Run(); err != nil {
		if detail := strings.TrimSpace(string(stderr.bytes)); detail != "" {
			return fmt.Errorf("%s: %w", detail, err)
		}
		return err
	}
	return nil
}

func sshCommand(ctx context.Context, target deploymentTarget, input io.Reader, script string, args ...string) (*exec.Cmd, error) {
	if err := target.validate(); err != nil {
		return nil, err
	}
	if target.pinned != "" {
		if !remoteFingerprint.MatchString(target.pinned) {
			return nil, errors.New("invalid remote identity")
		}
		script = pinnedDeploymentCheck(target.pinned) + script
	}
	command := deploymentSSHCommand(script, target.Directory, args...)
	cmd := exec.CommandContext(ctx, "ssh", "-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
		"-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3", "--", target.Host, command)
	cmd.Stdin = input
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

// sshStream runs producer and sends its output to script on the destination. When ssh returns, the end it read from
// is closed so that a producer still writing (the destination stopped reading, or failed) ends at once instead of
// blocking until the job's deadline (review F-01).
func sshStream(ctx context.Context, target deploymentTarget, producer *exec.Cmd, script string, args ...string) error {
	output, err := producer.StdoutPipe()
	if err != nil {
		return err
	}
	if err := producer.Start(); err != nil {
		return err
	}
	_, sendErr := sshScript(ctx, target, output, script, args...)
	_ = output.Close()
	waitErr := producer.Wait()
	if sendErr != nil {
		return sendErr // the producer's broken pipe follows from it
	}
	return waitErr
}

// sshPipe sends what produce writes to script on the destination. When ssh returns, the pipe is closed so that the
// producer ends at once (review F-01).
func sshPipe(ctx context.Context, target deploymentTarget, produce func(io.Writer) error, script string, args ...string) error {
	reader, writer := io.Pipe()
	produced := make(chan error, 1)
	go func() {
		err := produce(writer)
		writer.CloseWithError(err)
		produced <- err
	}()
	_, sendErr := sshScript(ctx, target, reader, script, args...)
	reader.CloseWithError(errors.New("the destination stopped reading"))
	produceErr := <-produced
	if sendErr != nil {
		return sendErr
	}
	return produceErr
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

// target is where the deployment is, with the identity it must still pin.
func (entry remoteDeployment) target() deploymentTarget {
	target := entry.deploymentTarget
	target.pinned = entry.Fingerprint
	return target
}

// pinnedDeploymentCheck stops a script sent to a registered deployment unless the deployment still pins the signing
// key this Launcher registered, the check ./admin gets from remoteAdminScript. $1 is the deployment directory. The
// fingerprint alphabet excludes shell and regular-expression metacharacters.
func pinnedDeploymentCheck(fingerprint string) string {
	return `if ! (cd -- "$1" && test "$(pwd -P)" = "$1" && test -f deployment.json && test ! -L deployment.json &&
  grep -Eq '"expected_public_key_fingerprint"[[:space:]]*:[[:space:]]*"` + fingerprint + `"' deployment.json); then
  echo "the deployment pins a signing key other than the one this Launcher registered: if it was rotated elsewhere, forget it and add it again" >&2
  exit 1
fi
`
}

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
	if action == "start" || action == "restart" {
		return ui.remoteStart(r, entry, action)
	}
	if action != "status" && action != "logs" && action != "stop" {
		return nil, http.StatusBadRequest, errors.New("unknown remote operation")
	}
	if r.Method == http.MethodGet && action != "status" && action != "logs" {
		return nil, http.StatusMethodNotAllowed, errors.New("use POST to change the remote runtime")
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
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

// remoteStart starts or restarts a deployment as a job (review F-15): compose up, the wait for its launcher, the
// engine's start and the proxy take longer than a page request may wait, and an SSH session cut midway would leave
// the proxy down. POST starts it, GET on the same route reports it.
func (ui *WebUI) remoteStart(r *http.Request, entry remoteDeployment, action string) (any, int, error) {
	if r.Method == http.MethodGet {
		ui.deploymentMu.Lock()
		defer ui.deploymentMu.Unlock()
		return ui.deployments[updateJobPrefix+entry.ID], 0, nil
	}
	first := "Starting (containers, launcher, engine, then the Web UI proxy)"
	if action == "restart" {
		first = "Restarting (stop, then containers, launcher, engine and the Web UI proxy)"
	}
	return ui.remoteJob(entry, first, func(ctx context.Context, _ func(string)) (string, error) {
		out, err := entry.admin(ctx, nil, action)
		if err != nil {
			return "", err
		}
		var status Status
		if json.Unmarshal([]byte(out), &status) != nil || status.Alias != entry.Alias || status.State == "" {
			return "", errors.New("remote administration returned an invalid runtime state")
		}
		return "Instance " + string(status.State), nil
	})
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

// removeRemoteDeployment stops and removes the containers and the Compose network of a deployment, deletes its
// directory on the server and forgets it.
// Its images stay in the server's Docker. With $2 = keep, its backups/ is first moved beside the directory, under
// <directory>-backups-<UTC time>, whose path is printed: they hold the world, the keys and the data of the instance.
const removeRemoteDeployment = `set -eu
cd -- "$1"
test -f deployment.json && test -x admin
project=$(sed -n "s/^export BRIQUE_PROJECT='\\(.*\\)'$/\\1/p" admin)
./admin stop >/dev/null 2>&1 || true
# The removal waits for any ./admin operation still running (a backup, a switch) and holds its lock: nothing starts on
# a directory being deleted (review F-12).
exec 9>>admin.lock
if ! flock -w 60 -x 9; then
    echo "an operation is still running on this deployment: try again when it ends" >&2
    exit 1
fi
if [ -n "$project" ]; then
    docker ps -aq --filter "label=com.docker.compose.project=$project" | xargs -r docker rm -f >/dev/null
    docker network ls -q --filter "label=com.docker.compose.project=$project" | xargs -r docker network rm >/dev/null
fi
cd /
if [ "${2:-}" = keep ] && [ -d "$1/backups" ] && [ ! -L "$1/backups" ]; then
    kept="${1%/}-backups-$(date -u +%Y%m%dT%H%M%SZ)"
    test ! -e "$kept"
    mv -- "$1/backups" "$kept"
    printf '%s\n' "$kept"
fi
rm -rf -- "$1"
`

func (ui *WebUI) remoteRemove(r *http.Request, entry remoteDeployment) (any, int, error) {
	var request struct {
		DeleteFromServer bool `json:"delete_from_server"`
		KeepBackups      bool `json:"keep_backups"`
	}
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	keptBackups := ""
	if request.DeleteFromServer {
		// Never under a running operation of this Launcher (review F-12).
		ui.deploymentMu.Lock()
		for _, job := range ui.deployments {
			if job.Running {
				ui.deploymentMu.Unlock()
				return nil, http.StatusConflict, inProgress("an operation on a deployment is running: remove it when it ends")
			}
		}
		key := updateJobPrefix + entry.ID
		ui.deployments[key] = deployJob{Target: &entry.deploymentTarget, Step: "Removing from the server", Running: true}
		ui.deploymentMu.Unlock()
		defer func() {
			ui.deploymentMu.Lock()
			delete(ui.deployments, key)
			ui.deploymentMu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		keep := ""
		if request.KeepBackups {
			keep = "keep"
		}
		output, err := sshScript(ctx, entry.target(), nil, removeRemoteDeployment, keep)
		if err != nil {
			return nil, 0, fmt.Errorf("remove the deployment from the server: %w", err)
		}
		keptBackups = strings.TrimSpace(string(output))
	}
	if err := ui.options.Store.forgetRemote(entry.ID); err != nil {
		return nil, 0, err
	}
	return map[string]any{"removed": request.DeleteFromServer, "forgotten": true, "kept_backups": keptBackups}, 0, nil
}
