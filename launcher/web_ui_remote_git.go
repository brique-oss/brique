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
	"net/url"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
)

// The Git of a deployed instance (engine/README.md, "Versioning a deployed instance with Git"): its state, Connect,
// Publish, Pull and Push, run through its ./admin.

type remoteGitState struct {
	Enabled    bool            `json:"enabled"`
	URL        string          `json:"url,omitempty"`
	Branch     string          `json:"branch,omitempty"`
	Transport  string          `json:"transport,omitempty"`
	Connected  bool            `json:"connected"`
	PublicKey  string          `json:"public_key,omitempty"`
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
	}
	if err := decodeWebUIBody(r, &request); err != nil {
		return nil, http.StatusBadRequest, err
	}
	switch operation {
	case "connect":
		ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
		defer cancel()
		state, err := connectRemoteGit(ctx, entry, request.Username, request.Token)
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
			if strings.Contains(out, "already matches") {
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
			return nil, http.StatusConflict, errors.New("a deployment or an operation on a deployment is already running")
		}
	}
	job := deployJob{Target: &entry.deploymentTarget, Step: first, Running: true, sourceAlias: sourceAlias}
	ui.deployments[key] = job
	go func() {
		ctx, cancel := context.WithTimeout(ui.workspaceContext, 60*time.Minute)
		defer cancel()
		update := func(step string) {
			job.Step = step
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
	raw, err := sshScript(ctx, entry.deploymentTarget, nil, `set -eu; cat -- "$1/deployment.json"`)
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
	raw, err := sshScript(ctx, entry.deploymentTarget, nil, `set -eu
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
// add to the Git host) and the host key recorded on first connection.
func connectRemoteGit(ctx context.Context, entry remoteDeployment, username, token string) (remoteGitState, error) {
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
		if _, err := sshScript(ctx, entry.deploymentTarget, bytes.NewReader(input), `set -eu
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
		host, port, err := gitSSHHost(manifest.Git.URL)
		if err != nil {
			return remoteGitState{}, err
		}
		if _, err := sshScript(ctx, entry.deploymentTarget, nil, `set -eu
cd -- "$1/git-credential"
umask 077
image=$(sed -n "s/^export BRIQUE_GIT_IMAGE='\(.*\)'$/\1/p" ../admin)
test -n "$image"
if [ ! -s deploy_key ]; then
  docker run --rm --user "$(id -u):$(id -g)" --network none --mount "type=bind,src=$1/git-credential,dst=/credential" \
    --entrypoint ssh-keygen "$image" -q -t ed25519 -N '' -C "brique-deployment" -f /credential/deploy_key
fi
docker run --rm --user "$(id -u):$(id -g)" --entrypoint ssh-keyscan "$image" -T 10 -p "$3" "$2" > known_hosts.new 2>/dev/null
test -s known_hosts.new
mv -f known_hosts.new known_hosts
`, host, port); err != nil {
			return remoteGitState{}, fmt.Errorf("prepare the SSH deploy key: %w", err)
		}
	default:
		return remoteGitState{}, fmt.Errorf("the %s transport needs no connection", transport)
	}
	return readRemoteGit(ctx, entry)
}

// gitSSHHost is the host and port of an SSH Git URL: ssh://[user@]host[:port]/path or [user@]host:path.
func gitSSHHost(raw string) (string, string, error) {
	if strings.HasPrefix(raw, "ssh://") {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Hostname() == "" {
			return "", "", errors.New("the Git URL has no host")
		}
		port := parsed.Port()
		if port == "" {
			port = "22"
		}
		return parsed.Hostname(), port, nil
	}
	if strings.Contains(raw, "://") {
		return "", "", errors.New("the Git URL is not an SSH URL")
	}
	rest := raw
	if at := strings.LastIndex(rest, "@"); at >= 0 {
		rest = rest[at+1:]
	}
	host, _, found := strings.Cut(rest, ":")
	if !found || host == "" || strings.ContainsAny(host, "/ ") {
		return "", "", errors.New("the Git URL has no host")
	}
	return host, "22", nil
}
