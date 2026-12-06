/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"brique_engine/platform/locking"
)

type GitStatus struct {
	Branch  string   `json:"branch"`
	Head    string   `json:"head"`
	Changes []string `json:"changes"`
}

type GitPushResult struct {
	Local     string `json:"local,omitempty"`
	Remote    string `json:"remote,omitempty"`
	Published bool   `json:"published"`
}

func (role GitRole) Status(ctx context.Context) (GitStatus, error) {
	if err := role.validateRepository(ctx); err != nil {
		return GitStatus{}, err
	}
	head, err := role.ref(ctx, "HEAD^{commit}")
	if err != nil {
		return GitStatus{}, err
	}
	changes, err := role.statusChanges(ctx)
	if err != nil {
		return GitStatus{}, err
	}
	return GitStatus{Branch: role.manifest.Git.Branch, Head: head, Changes: changes}, nil
}

func (role GitRole) statusChanges(ctx context.Context) ([]string, error) {
	data, err := role.run(ctx, "status", "--porcelain=v1", "--no-renames", "--untracked-files=all", "-z")
	if err != nil {
		return nil, err
	}
	rows := gitRecords(data)
	for _, row := range rows {
		if len(row) < 4 || row[2] != ' ' {
			return nil, errors.New("invalid Git status output")
		}
	}
	return rows, nil
}

func (role GitRole) PreparePull(ctx context.Context) (GitPlan, error) {
	if err := role.requireSpace(); err != nil {
		return GitPlan{}, err
	}
	if err := removeGitPlan(role.stage); err != nil {
		return GitPlan{}, err
	}
	status, err := role.Status(ctx)
	if err != nil {
		return GitPlan{}, err
	}
	if len(status.Changes) != 0 {
		return GitPlan{}, errors.New("pull requires a clean checkout and index")
	}
	remote, err := role.fetch(ctx)
	if err != nil {
		return GitPlan{}, err
	}
	plan := GitPlan{Kind: "pull", Before: status.Head, After: remote}
	if remote == status.Head {
		return plan, nil
	}
	if err := role.validateHistory(ctx, status.Head, remote); err != nil {
		return GitPlan{}, err
	}
	changes, err := role.changedFiles(ctx, status.Head, remote)
	if err != nil {
		return GitPlan{}, err
	}
	if err := role.rejectUntrackedCollisions(ctx, changes); err != nil {
		return GitPlan{}, err
	}
	plan, err = role.classifyPlan(ctx, plan, changes)
	if err != nil {
		return GitPlan{}, err
	}
	return plan, role.candidate(ctx, plan)
}

func (role GitRole) rejectUntrackedCollisions(ctx context.Context, changes []string) error {
	raw, err := role.run(ctx, "ls-files", "--others", "-z")
	if err != nil {
		return err
	}
	changed := map[string]bool{}
	ancestors := map[string]bool{}
	for _, file := range changes {
		changed[file] = true
		for at := strings.LastIndexByte(file, '/'); at >= 0; at = strings.LastIndexByte(file[:at], '/') {
			ancestors[file[:at]] = true
		}
	}
	for _, untracked := range gitRecords(raw) {
		if changed[untracked] || ancestors[untracked] {
			return errors.New("Git update overlaps an untracked or ignored file")
		}
		for at := strings.LastIndexByte(untracked, '/'); at >= 0; at = strings.LastIndexByte(untracked[:at], '/') {
			if changed[untracked[:at]] {
				return errors.New("Git update overlaps an untracked or ignored file")
			}
		}
	}
	return nil
}

func (role GitRole) ApplyPull(ctx context.Context, recover bool) error {
	lock, err := locking.AcquireDirectoryLock(filepath.Join(role.checkout, "root"))
	if err != nil {
		return fmt.Errorf("Git checkout requires a stopped root: %w", err)
	}
	defer lock.Close()
	if err := role.validateRepository(ctx); err != nil {
		return err
	}
	plan, err := readGitPlan(role.stage)
	if err != nil || plan.Kind != "pull" {
		return errors.New("no prepared pull candidate")
	}
	head, err := role.ref(ctx, "HEAD^{commit}")
	if err != nil {
		return err
	}
	if !recover {
		if err := role.applyPull(ctx, plan, head); err != nil {
			return err
		}
		return role.recordGitOutcome(plan, "applied")
	}
	if err := role.recoverPull(ctx, plan, head); err != nil {
		return err
	}
	return role.recordGitOutcome(plan, "recovered")
}

func (role GitRole) applyPull(ctx context.Context, plan GitPlan, head string) error {
	if head != plan.Before {
		return errors.New("checkout moved since pull preparation")
	}
	changes, err := role.statusChanges(ctx)
	if err != nil || len(changes) != 0 {
		return errors.New("checkout changed since pull preparation")
	}
	files, err := role.changedFiles(ctx, plan.Before, plan.After)
	if err != nil {
		return err
	}
	if err := checkGitChanges(files); err != nil {
		return err
	}
	if err := role.rejectUntrackedCollisions(ctx, files); err != nil {
		return err
	}
	if _, err := role.run(ctx, "read-tree", "-m", "-u", plan.Before, plan.After); err != nil {
		return err
	}
	_, err = role.run(ctx, "update-ref", "-m", "brique-admin pull", role.branch(), plan.After, plan.Before)
	return err
}

func (role GitRole) recoverPull(ctx context.Context, plan GitPlan, head string) error {
	if head != plan.Before && head != plan.After {
		return errors.New("checkout moved outside the interrupted pull")
	}
	if _, err := role.run(ctx, "diff-files", "--quiet", "--"); err != nil {
		return errors.New("checkout differs from its index; leave the instance stopped and consult the backup")
	}
	index, err := role.indexTree(ctx)
	if err != nil {
		return err
	}
	before, err := role.ref(ctx, plan.Before+"^{tree}")
	if err != nil {
		return err
	}
	after, err := role.ref(ctx, plan.After+"^{tree}")
	if err != nil {
		return err
	}
	switch index {
	case before:
	case after:
		files, err := role.changedFiles(ctx, plan.Before, plan.After)
		if err != nil {
			return err
		}
		if err := checkGitChanges(files); err != nil {
			return err
		}
		if err := role.rejectUntrackedCollisions(ctx, files); err != nil {
			return err
		}
		if _, err := role.run(ctx, "read-tree", "-m", "-u", plan.After, plan.Before); err != nil {
			return err
		}
	default:
		return errors.New("Git index differs from both validated revisions")
	}
	if head == plan.After {
		_, err = role.run(ctx, "update-ref", "-m", "brique-admin recover pull", role.branch(), plan.Before, plan.After)
	}
	return err
}

func (role GitRole) indexTree(ctx context.Context) (string, error) {
	raw, err := role.run(ctx, "write-tree")
	id := strings.TrimSpace(string(raw))
	if err != nil || !gitObjectID.MatchString(id) {
		return "", errors.New("Git index does not describe a complete tree")
	}
	return id, nil
}

func (role GitRole) PreparePush(ctx context.Context) (GitPlan, error) {
	lock, err := locking.AcquireDirectoryLock(filepath.Join(role.checkout, "root"))
	if err != nil {
		return GitPlan{}, fmt.Errorf("Git commit requires a stopped root: %w", err)
	}
	defer lock.Close()
	if err := role.requireSpace(); err != nil {
		return GitPlan{}, err
	}
	if err := removeGitPlan(role.stage); err != nil {
		return GitPlan{}, err
	}
	status, err := role.Status(ctx)
	if err != nil {
		return GitPlan{}, err
	}
	var selected []string
	for _, change := range status.Changes {
		file := change[3:]
		if gitAllowedPath(file) {
			selected = append(selected, file)
		} else if change[0] != ' ' && change[0] != '?' {
			return GitPlan{}, fmt.Errorf("protected file already staged: %q", file)
		}
	}
	if len(selected) != 0 {
		input := strings.NewReader(strings.Join(selected, "\x00") + "\x00")
		if _, err := role.git(ctx, []string{"GIT_LITERAL_PATHSPECS=1"}, input, "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return GitPlan{}, err
		}
	}
	tree, err := role.indexTree(ctx)
	if err != nil {
		return GitPlan{}, err
	}
	plan := GitPlan{Kind: "push", Before: status.Head, After: tree}
	changes, err := role.changedFiles(ctx, status.Head, tree)
	if err != nil {
		return GitPlan{}, err
	}
	if err := checkGitChanges(changes); err != nil {
		return GitPlan{}, err
	}
	plan, err = role.classifyPlan(ctx, plan, changes)
	if err != nil {
		return GitPlan{}, err
	}
	return plan, role.candidate(ctx, plan)
}

func (role GitRole) Push(ctx context.Context, message string) (GitPushResult, error) {
	if strings.TrimSpace(message) == "" || len(message) > 4096 || strings.ContainsRune(message, 0) {
		return GitPushResult{}, errors.New("push requires a commit message of at most 4096 bytes")
	}
	lock, err := locking.AcquireDirectoryLock(filepath.Join(role.checkout, "root"))
	if err != nil {
		return GitPushResult{}, fmt.Errorf("Git push requires a stopped root: %w", err)
	}
	defer lock.Close()
	if err := role.validateRepository(ctx); err != nil {
		return GitPushResult{}, err
	}
	plan, err := readGitPlan(role.stage)
	if err != nil || plan.Kind != "push" {
		return GitPushResult{}, errors.New("no prepared push candidate")
	}
	head, err := role.ref(ctx, "HEAD^{commit}")
	if err != nil || head != plan.Before {
		return GitPushResult{}, errors.New("checkout moved since push preparation")
	}
	result := GitPushResult{Local: head}
	tree, err := role.indexTree(ctx)
	if err != nil || tree != plan.After {
		return result, errors.New("index changed since push preparation")
	}
	original, err := role.ref(ctx, head+"^{tree}")
	if err != nil {
		return result, err
	}
	if original != tree {
		if err := role.commit(ctx, message); err != nil {
			return result, err
		}
		result.Local, err = role.ref(ctx, "HEAD^{commit}")
		if err != nil {
			return result, err
		}
	}
	result.Remote, err = role.fetch(ctx)
	if err != nil {
		return result, err
	}
	if err := role.validateHistory(ctx, result.Remote, result.Local); err != nil {
		return result, err
	}
	_, err = role.network(ctx, "push", "--porcelain", "--no-follow-tags", "--no-recurse-submodules", "--",
		role.manifest.Git.URL, result.Local+":"+role.branch())
	if err != nil {
		return result, errors.New("remote refused the push; the local commit remains")
	}
	result.Remote, result.Published = result.Local, true
	return result, nil
}

func (role GitRole) commit(ctx context.Context, message string) error {
	args := []string{"-c", "user.name=Brique " + role.manifest.Alias,
		"-c", "user.email=brique+" + role.manifest.Alias + "@localhost"}
	signing := "--no-gpg-sign"
	if role.manifest.Git.RequireSignedCommits {
		key, err := role.credentialFile("signing_key")
		if err != nil {
			return err
		}
		args = append(args, "-c", "gpg.format=ssh", "-c", "user.signingkey="+key)
		signing = "--gpg-sign"
	}
	args = append(args, "commit", signing, "--file=-")
	_, err := role.git(ctx, nil, strings.NewReader(message+"\n"), args...)
	return err
}

// PublishBranch pushes the checkout's commit to the deployment branch of the remote, without a new commit: the first
// push of a branch the deployment created (engine/README.md, "Versioning a deployed instance with Git"). Git refuses
// it when the remote branch has diverged.
func (role GitRole) PublishBranch(ctx context.Context) (GitPushResult, error) {
	if err := role.validateRepository(ctx); err != nil {
		return GitPushResult{}, err
	}
	head, err := role.ref(ctx, "HEAD^{commit}")
	if err != nil {
		return GitPushResult{}, err
	}
	result := GitPushResult{Local: head}
	if _, err := role.network(ctx, "push", "--porcelain", "--no-follow-tags", "--no-recurse-submodules", "--",
		role.manifest.Git.URL, head+":"+role.branch()); err != nil {
		return result, errors.New("the remote refused the branch: check the credential, or merge the remote branch first")
	}
	result.Remote = head
	return result, nil
}
