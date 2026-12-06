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
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"

	"brique_engine/contracts/deployment"
	"brique_engine/platform/filesystem"
	"brique_engine/platform/protectedfile"
)

type GitPlan struct {
	Kind          string `json:"kind"`
	Before        string `json:"before"`
	After         string `json:"after"`
	UIChanged     bool   `json:"ui_changed"`
	PolicyChanged bool   `json:"policy_changed"`
}

func (role GitRole) PreparedPlan() (GitPlan, error) { return readGitPlan(role.stage) }

func readGitPlan(directory string) (GitPlan, error) {
	var plan GitPlan
	raw, err := protectedfile.ReadProtectedFile(directory, gitStagePlan, protectedfile.ProtectedFileOptions{MaxBytes: 64 << 10})
	if err != nil {
		return plan, err
	}
	if err := deployment.DecodeDocument(bytes.NewReader(raw), 64<<10, &plan); err != nil {
		return plan, err
	}
	if (plan.Kind != "pull" && plan.Kind != "push") || !gitObjectID.MatchString(plan.Before) || !gitObjectID.MatchString(plan.After) {
		return GitPlan{}, errors.New("invalid staged Git candidate")
	}
	return plan, nil
}

func gitAllowedPath(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00:\r\n") {
		return false
	}
	if name == "security/access.json" || name == ".gitignore" || name == ".gitattributes" || name == "README.md" {
		return true
	}
	if !strings.HasPrefix(name, "root/") {
		return false
	}
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		switch part {
		case ".git", ".gitmodules", ".lfsconfig", ".env", ".spark", "node_modules", "envs", "wrapper", "code", "build",
			"machine", "git-credential", "secrets", "secret", "credentials", "keys", "tokens.json", "run",
			"tmp", "trace", "logs", "publication", "projection", "matter", "security", "package.json",
			"package-lock.json", "go.mod", "go.sum", "cargo.toml", "cargo.lock", "pyproject.toml":
			return false
		}
		if strings.HasPrefix(part, ".env.") || strings.HasPrefix(part, "requirements") ||
			strings.HasSuffix(part, ".pem") || strings.HasSuffix(part, ".key") ||
			strings.HasSuffix(part, ".data") || strings.HasSuffix(part, ".matter.json") ||
			strings.HasSuffix(part, ".sqlite") || strings.HasSuffix(part, ".jsonl") {
			return false
		}
	}
	return true
}

func checkGitChanges(files []string) error {
	for _, file := range files {
		if !gitAllowedPath(file) {
			return fmt.Errorf("Git change targets protected or image-owned path %q", file)
		}
	}
	return nil
}

func (role GitRole) validateHistory(ctx context.Context, from, to string) error {
	if _, err := role.run(ctx, "merge-base", "--is-ancestor", from, to); err != nil {
		return errors.New("remote and local histories do not permit a fast-forward")
	}
	out, err := role.run(ctx, "rev-list", "--max-count=4097", from+".."+to)
	if err != nil {
		return err
	}
	commits := strings.Fields(string(out))
	if len(commits) > 4096 {
		return errors.New("Git update exceeds the commit validation limit")
	}
	var signers string
	if len(commits) != 0 && role.manifest.Git.RequireSignedCommits {
		signers, err = role.credentialFile("allowed_signers")
		if err != nil {
			return err
		}
	}
	for _, commit := range commits {
		if !gitObjectID.MatchString(commit) {
			return errors.New("invalid Git object identifier")
		}
		if signers != "" {
			if _, err := role.run(ctx, "-c", "gpg.format=ssh", "-c", "gpg.ssh.allowedSignersFile="+signers, "verify-commit", commit); err != nil {
				return fmt.Errorf("required SSH signature is invalid or absent on %s", commit)
			}
		}
		data, err := role.run(ctx, "diff-tree", "--root", "-m", "--no-commit-id", "--name-only", "--no-renames", "-r", "-z", commit)
		if err != nil {
			return err
		}
		if err := checkGitChanges(gitRecords(data)); err != nil {
			return err
		}
	}
	return nil
}

func (role GitRole) changedFiles(ctx context.Context, before, after string) ([]string, error) {
	raw, err := role.run(ctx, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", before, after, "--")
	if err != nil {
		return nil, err
	}
	return gitRecords(raw), nil
}

func (role GitRole) candidate(ctx context.Context, plan GitPlan) error {
	if err := protectedfile.ValidateProtectedDirectory(role.stage, nil); err != nil {
		return err
	}
	tree, err := role.run(ctx, "ls-tree", "-r", "-z", plan.After)
	if err != nil {
		return err
	}
	for _, entry := range gitRecords(tree) {
		fields, name, ok := strings.Cut(entry, "\t")
		if !ok || !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00:\r\n") ||
			strings.HasPrefix(fields, "160000 ") || path.Base(name) == ".gitmodules" || path.Base(name) == ".lfsconfig" ||
			strings.EqualFold(name, ".git") || strings.Contains("/"+strings.ToLower(name)+"/", "/.git/") {
			return errors.New("Git tree contains unsupported paths, submodules or LFS configuration")
		}
	}
	temporary, err := os.MkdirTemp(role.stage, ".preparing-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temporary)
	target := filepath.Join(temporary, "candidate")
	if err := os.Mkdir(target, 0o700); err != nil {
		return err
	}
	env := []string{"GIT_INDEX_FILE=" + filepath.Join(temporary, "index")}
	if _, err := role.git(ctx, env, nil, "read-tree", plan.After); err != nil {
		return err
	}
	if _, err := role.git(ctx, env, nil, "checkout-index", "--all", "--prefix="+target+string(os.PathSeparator)); err != nil {
		return err
	}
	if err := inspectGitCandidate(target); err != nil {
		return err
	}
	if plan.PolicyChanged {
		if err := role.checkGitPolicySource(target); err != nil {
			return err
		}
	}
	// No live checkout is replaced here. The candidate directory is private
	// staging, and only its current plan is eligible for the apply operation.
	destination := filepath.Join(role.stage, "candidate")
	if err := os.RemoveAll(destination); err != nil {
		return err
	}
	if err := os.Rename(target, destination); err != nil {
		return err
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return err
	}
	return protectedfile.WriteProtectedFile(role.stage, gitStagePlan, append(raw, '\n'), 0o600)
}

func (role GitRole) checkGitPolicySource(candidate string) error {
	file := filepath.Join(candidate, "security", "access.json")
	if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	raw, err := readColdFile(file, 1<<20)
	if err != nil {
		return err
	}
	if role.validatePolicy == nil {
		return errors.New("Git policy source validation is unavailable")
	}
	return role.validatePolicy(raw)
}

func inspectGitCandidate(directory string) error {
	return filepath.WalkDir(directory, func(file string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			name, err := filepath.Rel(directory, file)
			if err != nil {
				return err
			}
			link, err := os.Readlink(file)
			if err != nil || !archiveLinkWithinTree("instance/"+filepath.ToSlash(name), link) {
				return errors.New("Git candidate contains a link outside the checkout")
			}
			return nil
		}
		if entry.Name() == ".gitattributes" {
			data, err := readColdFile(file, 64<<10)
			if err != nil {
				return err
			}
			if strings.Contains(strings.ToLower(string(data)), "filter=") {
				return errors.New("Git filters and LFS are unsupported")
			}
		}
		input, err := os.Open(file)
		if err != nil {
			return err
		}
		defer input.Close()
		prefix, err := io.ReadAll(io.LimitReader(input, 128))
		if err != nil {
			return err
		}
		if strings.HasPrefix(string(prefix), "version https://git-lfs.github.com/spec/v1") {
			return errors.New("Git LFS pointers are unsupported")
		}
		return nil
	})
}

func (role GitRole) classifyPlan(ctx context.Context, plan GitPlan, changes []string) (GitPlan, error) {
	for _, name := range changes {
		if name == "security/access.json" {
			plan.PolicyChanged = true
		}
		spaced := "/" + name + "/"
		if strings.Contains(spaced, "/ui/") || strings.Contains(spaced, "/ui_block/") {
			plan.UIChanged = true
		}
		if path.Base(name) == "context.json" {
			before, err := role.gitUIConfig(ctx, plan.Before, name)
			if err != nil {
				return plan, err
			}
			after, err := role.gitUIConfig(ctx, plan.After, name)
			if err != nil {
				return plan, err
			}
			plan.UIChanged = plan.UIChanged || !reflect.DeepEqual(before, after)
		}
	}
	return plan, nil
}

func (role GitRole) gitUIConfig(ctx context.Context, object, name string) (any, error) {
	raw, err := role.run(ctx, "show", object+":"+name)
	if err != nil {
		return nil, nil
	}
	var descriptor struct {
		Brique struct {
			UI any `json:"ui_config"`
		} `json:"brique"`
	}
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		return nil, fmt.Errorf("invalid Context descriptor %q", name)
	}
	return descriptor.Brique.UI, nil
}

func removeGitPlan(stage string) error {
	if err := protectedfile.ValidateProtectedDirectory(stage, nil); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(stage, gitStagePlan)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	filesystem.SyncDir(stage)
	return nil
}
