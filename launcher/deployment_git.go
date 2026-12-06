/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/platform/protectedfile"
	"brique_engine/platform/storage"
)

const (
	gitOutputLimit = 32 << 20
	gitFetchRef    = "refs/brique/admin/fetched"
	gitStagePlan   = "plan.json"
)

var gitObjectID = regexp.MustCompile(`^([a-f0-9]{40}|[a-f0-9]{64})$`)

type GitRole struct {
	manifest       deployment.Manifest
	checkout       string
	stage          string
	credential     string
	transport      string
	validatePolicy func([]byte) error
}

func NewGitRole(manifest deployment.Manifest, checkout, stage, credential string, validatePolicy func([]byte) error) (GitRole, error) {
	transport, err := manifest.Git.Transport()
	if err != nil {
		return GitRole{}, err
	}
	return GitRole{manifest, checkout, stage, credential, transport, validatePolicy}, nil
}

func (role GitRole) branch() string { return "refs/heads/" + role.manifest.Git.Branch }

func (role GitRole) run(ctx context.Context, args ...string) ([]byte, error) {
	return role.git(ctx, nil, nil, args...)
}

func (role GitRole) git(ctx context.Context, extraEnv []string, input io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{
		"--git-dir=" + filepath.Join(role.checkout, ".git"), "--work-tree=" + role.checkout,
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "credential.helper=",
		"-c", "http.sslVerify=true", "-c", "http.followRedirects=false", "-c", "protocol.allow=never",
		"-c", "transfer.fsckObjects=true", "-c", "submodule.recurse=false", "-c", "gc.auto=0",
		"-c", "maintenance.auto=false", "-c", "push.followTags=false", "-c", "core.quotePath=true",
	}, args...)...)
	cmd.Dir = role.checkout
	cmd.Env = append([]string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_OPTIONAL_LOCKS=0",
		"GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=" + role.transport,
	}, extraEnv...)
	cmd.Stdin = input
	output := &boundedGitOutput{}
	cmd.Stdout, cmd.Stderr = output, io.Discard
	err := cmd.Run()
	if err != nil {
		return nil, fmt.Errorf("git %s failed: %w", args[0], err)
	}
	return output.data.Bytes(), nil
}

type boundedGitOutput struct{ data bytes.Buffer }

func (output *boundedGitOutput) Write(value []byte) (int, error) {
	if output.data.Len()+len(value) > gitOutputLimit {
		return 0, errors.New("Git output exceeds administrative bounds")
	}
	return output.data.Write(value)
}

func (role GitRole) validateRepository(ctx context.Context) error {
	if err := checkPortableCheckout(role.checkout); err != nil {
		return err
	}
	gitDir := filepath.Join(role.checkout, ".git")
	if _, err := readColdFile(filepath.Join(gitDir, "config"), 64<<10); err != nil {
		return err
	}
	for _, entry := range []string{"config.worktree", "info/grafts", "shallow", "MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-apply", "rebase-merge", "index.lock"} {
		if _, err := os.Lstat(filepath.Join(gitDir, entry)); !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("unsupported Git repository state: %s", entry)
		}
	}
	data, err := role.run(ctx, "config", "--no-includes", "--file", filepath.Join(gitDir, "config"), "--null", "--list")
	if err != nil {
		return err
	}
	remoteKey := "remote." + role.manifest.Git.Remote + ".url"
	fetchKey := "remote." + role.manifest.Git.Remote + ".fetch"
	remoteCount := 0
	for _, entry := range gitRecords(data) {
		key, value, _ := strings.Cut(entry, "\n")
		switch {
		case key == remoteKey:
			remoteCount++
			if value != role.manifest.Git.URL {
				return errors.New("checkout remote URL differs from the deployment")
			}
		case key == fetchKey:
		case allowedGitConfig(key, value):
		default:
			return fmt.Errorf("unsupported checkout configuration key %q", key)
		}
	}
	if remoteCount != 1 {
		return errors.New("checkout must have exactly one URL for the declared remote")
	}
	branch, err := role.run(ctx, "symbolic-ref", "--quiet", "HEAD")
	if err != nil || strings.TrimSpace(string(branch)) != role.branch() {
		return errors.New("checkout is not on the declared deployment branch")
	}
	return nil
}

func allowedGitConfig(key, value string) bool {
	switch key {
	case "core.repositoryformatversion":
		return value == "0" || value == "1"
	case "core.bare":
		return value == "false"
	case "core.filemode", "core.logallrefupdates", "core.ignorecase", "core.precomposeunicode", "core.autocrlf",
		"core.safecrlf", "core.hookspath", "user.name", "user.email", "extensions.objectformat":
		return true
	}
	return strings.HasPrefix(key, "branch.") && (strings.HasSuffix(key, ".remote") || strings.HasSuffix(key, ".merge"))
}

func gitRecords(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
}

func (role GitRole) network(ctx context.Context, args ...string) ([]byte, error) {
	if role.transport == "file" { // Local Git fixtures use the same plumbing without credentials.
		return role.run(ctx, args...)
	}
	if err := protectedfile.ValidateProtectedDirectory(role.credential, nil); err != nil {
		return nil, err
	}
	switch role.transport {
	case "ssh":
		key, err := role.credentialFile("deploy_key")
		if err != nil {
			return nil, err
		}
		hosts, err := role.credentialFile("known_hosts")
		if err != nil {
			return nil, err
		}
		return role.git(ctx, []string{
			"BRIQUE_GIT_SSH_KEY=" + key, "BRIQUE_GIT_SSH_HOSTS=" + hosts, "GIT_SSH_VARIANT=ssh",
			`GIT_SSH_COMMAND=ssh -F /dev/null -o BatchMode=yes -o IdentitiesOnly=yes -o IdentityAgent=none -o StrictHostKeyChecking=yes -o UpdateHostKeys=no -o GlobalKnownHostsFile=/dev/null -o UserKnownHostsFile="$BRIQUE_GIT_SSH_HOSTS" -i "$BRIQUE_GIT_SSH_KEY"`,
		}, nil, args...)
	case "https":
		username, err := role.credentialFile("username")
		if err != nil {
			return nil, err
		}
		token, err := role.credentialFile("token")
		if err != nil {
			return nil, err
		}
		helper, err := os.MkdirTemp("", "brique-git-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(helper)
		askpass := filepath.Join(helper, "askpass")
		const script = `#!/bin/sh
case "$1" in
    Username*) exec cat "$BRIQUE_GIT_USERNAME_FILE" ;;
    Password*) exec cat "$BRIQUE_GIT_TOKEN_FILE" ;;
    *) exit 1 ;;
esac
`
		if err := os.WriteFile(askpass, []byte(script), 0o500); err != nil {
			return nil, err
		}
		return role.git(ctx, []string{"GIT_ASKPASS=" + askpass,
			"BRIQUE_GIT_USERNAME_FILE=" + username, "BRIQUE_GIT_TOKEN_FILE=" + token}, nil, args...)
	default:
		return nil, errors.New("unsupported Git transport")
	}
}

func (role GitRole) credentialFile(name string) (string, error) {
	content, err := protectedfile.ReadProtectedFile(role.credential, name, protectedfile.ProtectedFileOptions{MaxBytes: 64 << 10})
	defer protectedfile.ZeroBytes(content)
	if err != nil || len(content) == 0 {
		return "", fmt.Errorf("Git credential %s is missing or unsafe", name)
	}
	return filepath.Join(role.credential, name), nil
}

func (role GitRole) requireSpace() error {
	for _, directory := range []string{role.checkout, role.stage} {
		available, err := storage.FreeDiskBytes(directory)
		if err != nil || available < 256<<20 {
			return errors.New("Git operation requires at least 256 MiB available on its checkout and staging filesystems")
		}
	}
	return nil
}

func (role GitRole) ref(ctx context.Context, name string) (string, error) {
	output, err := role.run(ctx, "rev-parse", "--verify", name)
	id := strings.TrimSpace(string(output))
	if err != nil || !gitObjectID.MatchString(id) {
		return "", fmt.Errorf("Git reference %s is unavailable", name)
	}
	return id, nil
}

func (role GitRole) fetch(ctx context.Context) (string, error) {
	_, err := role.network(ctx, "fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head",
		"--no-auto-maintenance", "--", role.manifest.Git.URL, "+"+role.branch()+":"+gitFetchRef)
	if err != nil {
		return "", errors.New("Git fetch failed for the declared remote and branch")
	}
	return role.ref(ctx, gitFetchRef+"^{commit}")
}
