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
	"net/http"
	"regexp"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
)

// The Git of a deployed instance (engine/README.md, "Versioning a deployed instance with Git"): its state, Connect,
// Publish, Pull and Push, run through its ./admin.

type remoteGitState struct {
	Enabled   bool   `json:"enabled"`
	URL       string `json:"url,omitempty"`
	Branch    string `json:"branch,omitempty"`
	Transport string `json:"transport,omitempty"`
	Connected bool   `json:"connected"`
	PublicKey string `json:"public_key,omitempty"`
	// HostKeys are the SHA-256 fingerprints of the Git host's SSH keys, waiting for the person to confirm them
	// before the first connection records them (review F-08).
	HostKeys   []string        `json:"host_keys,omitempty"`
	Status     json.RawMessage `json:"status,omitempty"`
	StatusText string          `json:"status_error,omitempty"`
}

func (ui *WebUI) remoteGit(r *http.Request) (any, int, error) {
	entry, err := ui.options.Store.remote(r.PathValue("remote"))
	if err != nil {
		return nil, http.StatusNotFound, err
	}
	operation := r.PathValue("operation")
	if r.Method == http.MethodGet && operation == "" {
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		state, err := readRemoteGit(ctx, entry)
		return state, 0, err
	}
	if r.Method == http.MethodGet {
		ui.deploymentMu.Lock()
		defer ui.deploymentMu.Unlock()
		return ui.deployments[updateJobPrefix+entry.ID], 0, nil
	}
	var request struct {
		Username string `json:"username,omitempty"`
		Token    string `json:"token,omitempty"`
		Message  string `json:"message,omitempty"`
		HostKeys string `json:"host_keys,omitempty"`
	}
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	switch operation {
	case "connect":
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		state, err := connectRemoteGit(ctx, entry, request.Username, request.Token, request.HostKeys)
		return state, 0, err
	case "publish":
		return ui.remoteJob(entry, "Publishing the branch", func(ctx context.Context, _ func(string)) (string, error) {
			if _, err := entry.admin(ctx, nil, "git", "publish"); err != nil {
				return "", err
			}
			return "Branch published", nil
		})
	case "pull":
		return ui.remoteJob(entry, "Pulling the branch (check, backup, apply, restart)", func(ctx context.Context, _ func(string)) (string, error) {
			out, err := entry.admin(ctx, nil, "git", "pull")
			if err != nil {
				return "", err
			}
			if remotePullIsCurrent(out) {
				return "Already up to date with the branch", nil
			}
			return "Pulled", nil
		})
	case "push":
		message := strings.TrimSpace(request.Message)
		if message == "" || len(message) > 4096 {
			return nil, http.StatusBadRequest, errors.New("enter a commit message")
		}
		return ui.remoteJob(entry, "Pushing the changes made on the server", func(ctx context.Context, _ func(string)) (string, error) {
			if _, err := entry.admin(ctx, nil, "git", "push", message); err != nil {
				return "", err
			}
			return "Pushed", nil
		})
	}
	return nil, http.StatusBadRequest, errors.New("unknown Git operation")
}

// remoteJob runs one long operation on a deployment in the background; GET on its route reports it.
func (ui *WebUI) remoteJob(entry remoteDeployment, first string, run func(context.Context, func(string)) (string, error)) (any, int, error) {
	ui.deploymentMu.Lock()
	defer ui.deploymentMu.Unlock()
	return ui.startRemoteJob(entry, first, "", run)
}

func (ui *WebUI) startRemoteJob(entry remoteDeployment, first, sourceAlias string, run func(context.Context, func(string)) (string, error)) (any, int, error) {
	key := updateJobPrefix + entry.ID
	for _, current := range ui.deployments {
		if current.Running {
			return nil, http.StatusConflict, inProgress("a deployment or an operation on a deployment is already running")
		}
	}
	job := deployJob{Target: &entry.deploymentTarget, Step: first, Running: true, sourceAlias: sourceAlias}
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
		result, err := run(ctx, update)
		if err != nil {
			job.Error = err.Error()
			return
		}
		update(result)
	}()
	return job, 0, nil
}

func readRemoteManifest(ctx context.Context, entry remoteDeployment) (deployment.Manifest, error) {
	raw, err := sshScript(ctx, entry.target(), nil, `set -eu; cat -- "$1/deployment.json"`)
	if err != nil {
		return deployment.Manifest{}, fmt.Errorf("read the installed deployment: %w", err)
	}
	var manifest deployment.Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return deployment.Manifest{}, errors.New("the installed deployment.json is unreadable")
	}
	return manifest, nil
}

func readRemoteGit(ctx context.Context, entry remoteDeployment) (remoteGitState, error) {
	manifest, err := readRemoteManifest(ctx, entry)
	if err != nil || manifest.Git == nil {
		return remoteGitState{}, err
	}
	transport, _ := manifest.Git.Transport()
	state := remoteGitState{Enabled: true, URL: manifest.Git.URL, Branch: manifest.Git.Branch, Transport: transport}
	raw, err := sshScript(ctx, entry.target(), nil, `set -eu
cd -- "$1/git-credential"
if [ -s token ] || [ -s known_hosts ]; then echo connected; fi
if [ -s deploy_key.pub ]; then cat deploy_key.pub; fi`)
	if err != nil {
		return state, err
	}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		switch {
		case line == "connected":
			state.Connected = true
		case strings.HasPrefix(line, "ssh-"):
			state.PublicKey = line
		}
	}
	if status, err := entry.admin(ctx, nil, "git", "status"); err != nil {
		state.StatusText = err.Error()
	} else if json.Valid([]byte(strings.TrimSpace(status))) {
		state.Status = json.RawMessage(strings.TrimSpace(status))
	}
	return state, nil
}

// connectRemoteGit gives the server write access to the repository: an HTTPS account name and token, written with
// mode 0600 and never shown again, or for SSH a deploy key generated on the server (its public key is returned to
// add to the Git host) and the host key recorded on first connection, once the person confirmed its fingerprints
// (hostKeys, comma-separated): a recorded host key is kept, and a host whose key changed is refused (review F-08).
func connectRemoteGit(ctx context.Context, entry remoteDeployment, username, token, hostKeys string) (remoteGitState, error) {
	manifest, err := readRemoteManifest(ctx, entry)
	if err != nil {
		return remoteGitState{}, err
	}
	if manifest.Git == nil {
		return remoteGitState{}, errors.New("this deployment is not versioned with Git")
	}
	transport, err := manifest.Git.Transport()
	if err != nil {
		return remoteGitState{}, err
	}
	switch transport {
	case "https":
		if strings.TrimSpace(username) == "" || strings.TrimSpace(token) == "" || strings.ContainsAny(username+token, "\r\n\x00") {
			return remoteGitState{}, errors.New("enter the account name and a token scoped to this repository")
		}
		input := []byte(username + "\n" + token + "\n")
		defer clear(input)
		if _, err := sshScript(ctx, entry.target(), bytes.NewReader(input), `set -eu
cd -- "$1/git-credential"
umask 077
IFS= read -r username
IFS= read -r token
printf '%s' "$username" > username.new && mv -f username.new username
printf '%s' "$token" > token.new && mv -f token.new token
`); err != nil {
			return remoteGitState{}, fmt.Errorf("store the Git credential: %w", err)
		}
	case "ssh":
		host, port, err := manifest.Git.SSHHost()
		if err != nil {
			return remoteGitState{}, err
		}
		if hostKeys != "" && !hostKeyList.MatchString(hostKeys) {
			return remoteGitState{}, errors.New("invalid host key fingerprints")
		}
		output, err := sshScript(ctx, entry.target(), nil, connectGitSSH, host, port, hostKeys)
		if err != nil {
			return remoteGitState{}, fmt.Errorf("prepare the SSH deploy key: %w", err)
		}
		if pending, found := strings.CutPrefix(strings.TrimSpace(string(output)), "confirm "); found {
			state, err := readRemoteGit(ctx, entry)
			state.HostKeys = strings.Split(pending, ",")
			return state, err
		}
	default:
		return remoteGitState{}, fmt.Errorf("the %s transport needs no connection", transport)
	}
	return readRemoteGit(ctx, entry)
}

// hostKeyList is a comma-separated list of OpenSSH SHA-256 fingerprints.
var hostKeyList = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}(,SHA256:[A-Za-z0-9+/]{43})*$`)

// connectGitSSH prepares the deploy key of a deployment, and records the Git host's key only once the person
// confirmed it: $2 host, $3 port, $4 the confirmed fingerprints. A first connection without them prints
// "confirm <fingerprints>" and records nothing. A recorded key is kept; a host that no longer offers it is refused.
const connectGitSSH = `set -eu
dir=$1
cd -- "$dir/git-credential"
umask 077
image=$(sed -n "s/^export BRIQUE_GIT_IMAGE='\(.*\)'$/\1/p" ../admin)
test -n "$image"
if [ ! -s deploy_key ]; then
  docker run --rm --user "$(id -u):$(id -g)" --network none --mount "type=bind,src=$dir/git-credential,dst=/credential" \
    --entrypoint ssh-keygen "$image" -q -t ed25519 -N '' -C "brique-deployment" -f /credential/deploy_key
fi
trap 'rm -f -- known_hosts.new' EXIT
docker run --rm --user "$(id -u):$(id -g)" --entrypoint ssh-keyscan "$image" -T 10 -p "$3" "$2" > known_hosts.new 2>/dev/null || true
if [ ! -s known_hosts.new ]; then
  echo "the Git host $2 did not answer with an SSH host key" >&2
  exit 1
fi
fingerprints() {
  docker run --rm --user "$(id -u):$(id -g)" --network none --mount "type=bind,src=$dir/git-credential,dst=/credential,readonly" \
    --entrypoint ssh-keygen "$image" -l -E sha256 -f "/credential/$1" | awk '{print $2}' | sort -u | paste -sd, -
}
scanned=$(fingerprints known_hosts.new)
if [ -s known_hosts ]; then
  for recorded in $(fingerprints known_hosts | tr , ' '); do
    case ",$scanned," in
      *",$recorded,"*) ;;
      *) echo "the SSH host key of $2 changed: it offers $scanned, this deployment recorded $recorded. If the Git host really changed its key, check the new one with it, remove git-credential/known_hosts on the server, then Connect again." >&2
         exit 1 ;;
    esac
  done
  exit 0
fi
if [ "${4:-}" != "$scanned" ]; then
  printf 'confirm %s\n' "$scanned"
  exit 0
fi
mv -f known_hosts.new known_hosts
`

// remotePullIsCurrent reads the result line brique-git ends a pull with: {"kind":"pull","result":"current"}
// when the checkout already matched the branch, the plan it applied otherwise. The words around it are for
// people and are not read.
func remotePullIsCurrent(out string) bool {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var result struct {
		Kind   string `json:"kind"`
		Result string `json:"result"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(lines[len(lines)-1])), &result) != nil {
		return false
	}
	return result.Kind == "pull" && result.Result == "current"
}
