//go:build unix

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"brique_engine/contracts/deployment"
	"brique_engine/contracts/publication"
	enginecontext "brique_engine/engine/context"
	"brique_engine/engine/security/policysrc"
	"brique_engine/platform/locking"
	"brique_engine/platform/protectedfile"
)

type gitFixture struct {
	role   GitRole
	writer string
	remote string
}

func testGit(t *testing.T, directory string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", directory, "-c", "user.name=Git Fixture",
		"-c", "user.email=fixture@example.invalid", "-c", "core.hooksPath=/dev/null", "-c", "init.templateDir=",
		"-c", "commit.gpgSign=false"}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"LC_ALL=C", "GIT_ALLOW_PROTOCOL=file"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v\n%s\n%s", args, err, raw, stderr.String())
	}
	return strings.TrimSpace(string(raw))
}

func gitFixtureWrite(t *testing.T, directory, name, content string) {
	t.Helper()
	dst := filepath.Join(directory, name)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newGitFixture(t *testing.T) gitFixture {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is unavailable")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	remote, writer, checkout, stage := filepath.Join(dir, "remote.git"), filepath.Join(dir, "editor"),
		filepath.Join(dir, "instance"), filepath.Join(dir, "git-stage")
	const branch = "instance/test"
	testGit(t, dir, "init", "--bare", "--initial-branch="+branch, remote)
	testGit(t, dir, "clone", "file://"+remote, writer)
	if err := os.Rename(supervisorTestRoot(t), filepath.Join(writer, "root")); err != nil {
		t.Fatal(err)
	}
	gitFixtureWrite(t, writer, ".gitignore", "root/matter/\n")
	testGit(t, writer, "add", ".")
	testGit(t, writer, "commit", "-m", "Initial architecture")
	testGit(t, writer, "push", "origin", "HEAD")
	testGit(t, dir, "clone", "file://"+remote, checkout)
	if err := os.Mkdir(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	role := GitRole{manifest: deployment.Manifest{Alias: "test",
		Git: &deployment.Git{Remote: "origin", URL: "file://" + remote, Branch: branch, Policy: "admin-only-fast-forward"}},
		checkout: checkout, stage: stage, transport: "file", validatePolicy: func(raw []byte) error {
			source, err := policysrc.Decode(raw)
			if err != nil {
				return err
			}
			return policysrc.Validate(source)
		}}
	return gitFixture{role, writer, remote}
}

func (fixture gitFixture) updateRemote(t *testing.T, name, content string) string {
	t.Helper()
	gitFixtureWrite(t, fixture.writer, name, content)
	testGit(t, fixture.writer, "add", "--", name)
	testGit(t, fixture.writer, "commit", "-m", "Update "+name)
	testGit(t, fixture.writer, "push", "origin", "HEAD")
	return testGit(t, fixture.writer, "rev-parse", "HEAD")
}

func TestDeploymentGitPullAndRecoverInPlace(t *testing.T) {
	fixture := newGitFixture(t)
	role, ctx := fixture.role, context.Background()
	const capacity = "root/capacity/example.read.json"
	fixture.updateRemote(t, capacity, `{"brique":{"cap_name":"example.read","kind":"dsl","lang":"brique_dsl"},"objective":{"name":"example.read"}}`)
	after := fixture.updateRemote(t, "security/access.json",
		`{"format":"brique-access-source","version":"1","instance_id":"test","policy_id":"test","principals":{}}`)
	const matter = "root/matter/durable.json"
	gitFixtureWrite(t, role.checkout, matter, "preserved")
	root := filepath.Join(role.checkout, "root")
	identity, err := locking.DirectoryObjectIdentity(root)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := role.PreparePull(ctx)
	if err != nil || plan.After != after || !plan.PolicyChanged || plan.UIChanged {
		t.Fatalf("pull plan = %#v, %v, want %q", plan, err, after)
	}
	candidate := filepath.Join(role.stage, "candidate")
	inventoryData := []byte(`{"format":"brique.deployment.wrappers","version":"1","platform":"linux/arm64","files":[],"wrappers":[]}`)
	inventory, err := deployment.ReadPrepared(bytes.NewReader(inventoryData), deployment.Digest(inventoryData), "linux/arm64", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := enginecontext.ValidatePreparedTree(filepath.Join(candidate, "root"), inventory); err != nil {
		t.Fatal(err)
	}
	if err := role.checkGitPolicySource(candidate); err != nil {
		t.Fatal(err)
	}
	gitFixtureWrite(t, candidate, "root/capacity/example.external.json",
		`{"brique":{"cap_name":"example.external","kind":"compiled","wrapper":"unavailable"}}`)
	if err := enginecontext.ValidatePreparedTree(filepath.Join(candidate, "root"), inventory); err == nil ||
		!strings.Contains(err.Error(), "absent from the prepared inventory") {
		t.Fatalf("candidate with an unavailable Wrapper = %v", err)
	}
	if _, err := os.Stat(filepath.Join(role.checkout, capacity)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("pull preparation touched the active checkout")
	}
	lock, err := locking.AcquireDirectoryLock(root)
	if err != nil {
		t.Fatal(err)
	}
	applyErr := role.ApplyPull(ctx, false)
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if applyErr == nil {
		t.Fatal("running instance accepted a checkout update")
	}

	for _, interruptBeforeRef := range []bool{false, true} {
		if interruptBeforeRef {
			// A process can die between updating the index and moving the branch.
			if _, err := role.run(ctx, "read-tree", "-m", "-u", plan.Before, plan.After); err != nil {
				t.Fatal(err)
			}
		} else if err := role.ApplyPull(ctx, false); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(role.checkout, capacity)); err != nil {
			t.Fatal(err)
		}
		if err := role.ApplyPull(ctx, true); err != nil {
			t.Fatal(err)
		}
		status, err := role.Status(ctx)
		if err != nil || status.Head != plan.Before || len(status.Changes) != 0 {
			t.Fatalf("recovered checkout status = %#v, %v", status, err)
		}
		if _, err := os.Stat(filepath.Join(role.checkout, capacity)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("recovered checkout still contains the incoming capacity")
		}
	}
	current, err := locking.DirectoryObjectIdentity(root)
	if err != nil || current != identity {
		t.Fatalf("root identity changed: %v, %v", current, err)
	}
	raw, err := os.ReadFile(filepath.Join(role.checkout, matter))
	if err != nil || string(raw) != "preserved" {
		t.Fatalf("durable Matter = %q, %v", raw, err)
	}
}

func TestDeploymentGitRefusesUnsafePulls(t *testing.T) {
	for _, scenario := range []struct {
		name string
		file string
		text string
		want string
	}{
		{"image-owned", "root/code/worker/main.py", "image-owned source", "image-owned path"},
		{"lfs", "root/document/lfs.md", "version https://git-lfs.github.com/spec/v1\n", "LFS pointers"},
		{"git-filter", ".gitattributes", "*.bin filter=lfs\n", "Git filters"},
		{"policy", "security/access.json", "{\"format\":\"unknown\"}", "access source"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := newGitFixture(t)
			fixture.updateRemote(t, scenario.file, scenario.text)
			if _, err := fixture.role.PreparePull(context.Background()); err == nil || !strings.Contains(err.Error(), scenario.want) {
				t.Fatalf("unsafe candidate: %v", err)
			}
			if _, err := os.Stat(filepath.Join(fixture.role.checkout, scenario.file)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("rejected candidate reached the checkout")
			}
		})
	}
	t.Run("dirty checkout", func(t *testing.T) {
		fixture := newGitFixture(t)
		fixture.updateRemote(t, "root/document/upstream.md", "remote")
		gitFixtureWrite(t, fixture.role.checkout, "root/document/local.md", "local")
		if _, err := fixture.role.PreparePull(context.Background()); err == nil || !strings.Contains(err.Error(), "clean checkout") {
			t.Fatalf("dirty pull = %v", err)
		}
	})
	t.Run("undeclared remote", func(t *testing.T) {
		fixture := newGitFixture(t)
		testGit(t, fixture.role.checkout, "config", "remote."+fixture.role.manifest.Git.URL+".url", "file:///unapproved")
		if _, err := fixture.role.PreparePull(context.Background()); err == nil || !strings.Contains(err.Error(), "unsupported checkout configuration") {
			t.Fatalf("pull with a second remote = %v", err)
		}
	})
}

func TestDeploymentGitPublicationMatchesCandidateContexts(t *testing.T) {
	candidate := t.TempDir()
	gitFixtureWrite(t, candidate, "context.json",
		`{"brique":{"children_list":["web"]}}`)
	gitFixtureWrite(t, candidate, "web/context.json",
		`{"brique":{"ui_config":{"adapter":"react","root_view":"Home"}}}`)
	for _, contexts := range [][]publication.UI{
		nil, {{ContextPath: "/root"}}, {{ContextPath: "/root/web"}, {ContextPath: "/root/other"}},
	} {
		if err := matchGitPublicationContexts(candidate, contexts); err == nil {
			t.Fatalf("publication accepted for %v", contexts)
		}
	}
	if err := matchGitPublicationContexts(candidate, []publication.UI{{ContextPath: "/root/web"}}); err != nil {
		t.Fatal(err)
	}
}

func TestDeploymentGitPushPreservesLocalCommitOnDivergence(t *testing.T) {
	fixture := newGitFixture(t)
	role, ctx := fixture.role, context.Background()
	gitFixtureWrite(t, role.checkout, "root/document/local.md", "local")
	gitFixtureWrite(t, role.checkout, "root/code/private/token.txt", "secret")
	gitFixtureWrite(t, role.checkout, "root/matter/durable.json", "state")
	// Even a configured repository hook cannot be run by the administrative role.
	hookDir := filepath.Join(t.TempDir(), "hooks")
	gitFixtureWrite(t, hookDir, "pre-commit", "#!/bin/sh\nexit 1\n")
	if err := os.Chmod(filepath.Join(hookDir, "pre-commit"), 0o700); err != nil {
		t.Fatal(err)
	}
	testGit(t, role.checkout, "config", "core.hooksPath", hookDir)
	first, err := role.PreparePush(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pushed, err := role.Push(ctx, "Update local architecture")
	if err != nil || !pushed.Published || pushed.Local == first.Before || pushed.Remote != pushed.Local {
		t.Fatalf("published = %#v, %v", pushed, err)
	}
	paths := testGit(t, fixture.remote, "ls-tree", "-r", "--name-only", "HEAD")
	if !strings.Contains(paths, "root/document/local.md") || strings.Contains(paths, "root/code/") || strings.Contains(paths, "root/matter/") {
		t.Fatalf("unexpected paths on remote: %q", paths)
	}
	testGit(t, fixture.writer, "pull", "--ff-only")
	remote := fixture.updateRemote(t, "root/document/remote.md", "remote")
	gitFixtureWrite(t, role.checkout, "root/document/local.md", "updated")
	second, err := role.PreparePush(ctx)
	if err != nil {
		t.Fatal(err)
	}
	refused, err := role.Push(ctx, "Keep this local commit")
	if err == nil || refused.Published || refused.Remote != remote || refused.Local == second.Before ||
		testGit(t, role.checkout, "rev-parse", "HEAD") != refused.Local ||
		testGit(t, fixture.remote, "rev-parse", "HEAD") != remote {
		t.Fatalf("refused = %#v, %v, want remote %q", refused, err, remote)
	}
	gitFixtureWrite(t, role.checkout, ".gitignore", "root/matter/\nroot/code/\n")
	testGit(t, role.checkout, "add", ".gitignore")
	testGit(t, role.checkout, "commit", "-m", "Hide ignored local runtime files")
	if _, err := role.PreparePull(ctx); err == nil || !strings.Contains(err.Error(), "fast-forward") {
		t.Fatalf("diverging pull = %v", err)
	}
}

func TestDeploymentGitTransitionChecksBackupAndPublication(t *testing.T) {
	fixture := setupColdTestDeployment(t)
	ctx := context.Background()
	store := Store{Directory: filepath.Join(fixture.directory, "launcher"),
		InspectPackage: func(context.Context, string) (RuntimeInspection, error) {
			return RuntimeInspection{Directory: fixture.runtimeDirectory, Manifest: fixture.runtime, Compatible: true}, nil
		}}
	if err := protectedfile.CreateProtectedDirectory(store.Directory); err != nil {
		t.Fatal(err)
	}
	if err := protectedfile.WriteProtectedFile(store.Directory, firstStartStoppedFile, []byte("stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := store.BootstrapPrepared(ctx, PreparedProfile{Manifest: fixture.manifest, WrapperManifest: "/opt/brique/wrappers.json"},
		AddOptions{RootPath: fixture.root, SecurityDirectory: fixture.machine, RuntimePath: fixture.runtimeDirectory})
	if err != nil {
		t.Fatal(err)
	}
	backup := fixture.backup(t)
	stage := filepath.Join(fixture.directory, "git-stage")
	if err := os.Mkdir(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	plan := GitPlan{Kind: "pull", Before: strings.Repeat("a", 40), After: strings.Repeat("b", 40)}
	writeColdTestJSON(t, filepath.Join(stage, gitStagePlan), plan)
	if err := CheckGitPublication(fixture.directory, "", "invalid"); err == nil {
		t.Fatal("Git accepted an unavailable publication")
	}
	if err := testDeploymentMaintenance.BeginGitTransition(fixture.directory, backup, "", "", false); err != nil {
		t.Fatal(err)
	}
	if err := CompleteGitTransition(fixture.directory, "applied"); err == nil {
		t.Fatal("Git marked an unconfirmed checkout applied")
	}
	writeColdTestJSON(t, filepath.Join(stage, gitStagePlan), GitPlan{Kind: "pull", Before: plan.After, After: plan.Before})
	if _, err := GitRecoverySelection(fixture.directory); err == nil {
		t.Fatal("Git accepted recovery using another candidate")
	}
	writeColdTestJSON(t, filepath.Join(stage, gitStagePlan), plan)
	writeColdTestJSON(t, filepath.Join(stage, gitOutcomeFile), gitOutcome{Plan: plan, Phase: "recovered"})
	if err := CompleteGitTransition(fixture.directory, "recovered"); err != nil {
		t.Fatal(err)
	}
	if pending, err := ReadGitTransition(store.Directory); pending != nil || err != nil {
		t.Fatalf("Git transition still pending: %#v, %v", pending, err)
	}
}

func TestDeploymentGitRequiresTrustedSSHCommitSignatures(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("OpenSSH is unavailable")
	}
	fixture := newGitFixture(t)
	role, ctx := fixture.role, context.Background()
	role.credential = t.TempDir()
	role.manifest.Git.RequireSignedCommits = true
	key := filepath.Join(role.credential, "signing_key")
	keygen := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key)
	if output, err := keygen.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, output)
	}
	publicKey, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	gitFixtureWrite(t, role.credential, "allowed_signers", "brique+test@localhost "+string(publicKey))
	gitFixtureWrite(t, role.checkout, "root/document/signed.md", "signed")
	if _, err := role.PreparePush(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := role.Push(ctx, "Signed instance source change")
	if err != nil || !result.Published {
		t.Fatalf("signed push = %#v, %v", result, err)
	}
	testGit(t, fixture.writer, "pull", "--ff-only")
	fixture.updateRemote(t, "root/document/unsigned.md", "unsigned")
	if _, err := role.PreparePull(ctx); err == nil || !strings.Contains(err.Error(), "required SSH signature") {
		t.Fatalf("unsigned pull = %v", err)
	}
}

// The origin of a deployed instance is read with the contract's parser before the deployment starts: the scp form
// is recorded as ssh://, an origin the server cannot use stops the request at once (review F-03).
func TestTheGitOriginOfADeploymentIsCheckedBeforeItStarts(t *testing.T) {
	for origin, want := range map[string]string{
		"git@github.com:me/world.git":        "ssh://git@github.com/me/world.git",
		"https://git.example/world.git":      "https://git.example/world.git",
		"https://me:token@git.example/w.git": "",
	} {
		directory := t.TempDir()
		for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", origin}} {
			if output, err := exec.Command("git", append([]string{"-C", directory}, args...)...).CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, output)
			}
		}
		got, err := deploymentGitOrigin(context.Background(), directory)
		if got != want || (err == nil) != (want != "") {
			t.Fatalf("origin %s = %q, %v; want %q", origin, got, err, want)
		}
	}
	if got, err := deploymentGitOrigin(context.Background(), t.TempDir()); got != "" || err != nil {
		t.Fatalf("an instance without Git = %q, %v", got, err)
	}
}
