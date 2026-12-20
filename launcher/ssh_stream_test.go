/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A destination that stops reading (ssh fails at once) frees the producer at once, instead of leaving it blocked on
// its pipe until the job's deadline (review F-01).
func TestAFailedSSHFreesItsProducer(t *testing.T) {
	fakeSSH(t, "exit 3")
	target := deploymentTarget{Host: "deploy@example.org", Directory: "/srv/brique"}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	started := time.Now()
	if err := sshStream(ctx, target, exec.CommandContext(ctx, "yes"), "cat > /dev/null"); err == nil {
		t.Fatal("a failed ssh was reported as sent")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the producing process stayed blocked %s after ssh failed", elapsed)
	}

	started = time.Now()
	endless := func(writer io.Writer) error {
		chunk := []byte(strings.Repeat("y", 64<<10))
		for {
			if _, err := writer.Write(chunk); err != nil {
				return err
			}
		}
	}
	if err := sshPipe(ctx, target, endless, "cat > /dev/null"); err == nil {
		t.Fatal("a failed ssh was reported as sent")
	}
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("the producing goroutine stayed blocked %s after ssh failed", elapsed)
	}
}

// The fake ssh runs the remote script here: what is streamed reaches it whole.
func TestAStreamReachesTheDestination(t *testing.T) {
	fakeSSH(t, "")
	target := deploymentTarget{Host: "deploy@example.org", Directory: "/srv/brique"}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := sshPipe(ctx, target, func(writer io.Writer) error { _, err := io.WriteString(writer, "hello\n"); return err },
		`test "$(cat)" = hello`); err != nil {
		t.Fatal(err)
	}
}

// Every script sent to a registered deployment first checks that it still pins the signing key this Launcher
// registered, not only ./admin (review F-02): Update, Git, Publish, backups and Remove cannot act on a deployment
// whose identity changed.
func TestEveryScriptToARegisteredDeploymentChecksItsIdentity(t *testing.T) {
	fakeSSH(t, "")
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pinned := "bk1_" + strings.Repeat("a", 43)
	if err := os.WriteFile(filepath.Join(directory, "deployment.json"), []byte(`{"expected_public_key_fingerprint": "`+pinned+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	entry := remoteDeployment{deploymentTarget: deploymentTarget{Host: "deploy@example.org", Directory: directory}, Fingerprint: pinned}
	if out, err := sshScript(ctx, entry.target(), nil, `echo ran`); err != nil || strings.TrimSpace(string(out)) != "ran" {
		t.Fatalf("the registered identity was refused: %q, %v", out, err)
	}
	entry.Fingerprint = "bk1_" + strings.Repeat("b", 43)
	out, err := sshScript(ctx, entry.target(), nil, `echo ran`)
	if err == nil || strings.Contains(string(out), "ran") || !strings.Contains(err.Error(), "pins a signing key other") {
		t.Fatalf("a script ran on a deployment pinning another key: %q, %v", out, err)
	}
	if err := sshStream(ctx, entry.target(), exec.CommandContext(ctx, "echo", "x"), `cat > /dev/null; echo ran`); err == nil {
		t.Fatal("a stream reached a deployment pinning another key")
	}
}

// fakeDeployment is a deployment directory on the "server" of fakeSSH, pinning a signing key, whose ./admin runs
// script.
func fakeDeployment(t *testing.T, script string) remoteDeployment {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pinned := "bk1_" + strings.Repeat("a", 43)
	if err := os.WriteFile(filepath.Join(directory, "deployment.json"), []byte(`{"expected_public_key_fingerprint": "`+pinned+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "admin"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return remoteDeployment{ID: "r1", Alias: "demo", Fingerprint: pinned,
		deploymentTarget: deploymentTarget{Host: "deploy@example.org", Directory: directory}}
}

// A remote start runs as a job: the page gets an answer at once and follows the start, however long the containers,
// the launcher, the engine and the proxy take (review F-15).
func TestARemoteStartRunsAsAJob(t *testing.T) {
	fakeSSH(t, "")
	entry := fakeDeployment(t, `sleep 1; printf '{"alias":"demo","state":"ready"}\n'`)
	ui := &WebUI{deployments: map[string]deployJob{}, workspaceContext: context.Background()}
	started := time.Now()
	answer, _, err := ui.remoteStart(httptest.NewRequest(http.MethodPost, "/", nil), entry, "start")
	if err != nil || !answer.(deployJob).Running || time.Since(started) > 500*time.Millisecond {
		t.Fatalf("start = %#v, %v after %s: it must answer at once with a running job", answer, err, time.Since(started))
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		answer, _, _ = ui.remoteStart(httptest.NewRequest(http.MethodGet, "/", nil), entry, "start")
		job := answer.(deployJob)
		if !job.Running {
			if job.Error != "" || job.Step != "Instance ready" {
				t.Fatalf("finished job = %#v", job)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the start job never finished")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// The deploy/ definition read from a server arrives whole, whatever its size: a bounded answer used to keep only its
// last MiB without a word (review F-17).
func TestTheServerDefinitionArrivesWholeWhateverItsSize(t *testing.T) {
	fakeSSH(t, "")
	entry := fakeDeployment(t, "")
	deploy := filepath.Join(entry.Directory, "instance", "deploy")
	if err := os.MkdirAll(deploy, 0o700); err != nil {
		t.Fatal(err)
	}
	big := strings.Repeat("x", 3<<20)
	for name, content := range map[string]string{"images.json": `{"images":{}}`, "large.bin": big} {
		if err := os.WriteFile(filepath.Join(deploy, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	definition, cleanup, err := serverDeploymentDefinition(context.Background(), entry.target())
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if raw, err := os.ReadFile(filepath.Join(definition, "large.bin")); err != nil || len(raw) != len(big) {
		t.Fatalf("large.bin arrived with %d bytes of %d: %v", len(raw), len(big), err)
	}
}

// Remove from server is refused while an operation on a deployment runs (review F-12), and a removal under way is
// itself a running operation that others wait for.
func TestRemoveFromServerWaitsForRunningOperations(t *testing.T) {
	fakeSSH(t, "exit 7")
	entry := fakeDeployment(t, "")
	ui := &WebUI{deployments: map[string]deployJob{"update:other": {Running: true}}, workspaceContext: context.Background()}
	request := func() *http.Request {
		return httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"delete_from_server":true}`))
	}
	if _, status, err := ui.remoteRemove(request(), entry); err == nil || status != http.StatusConflict {
		t.Fatalf("remove during an operation = %d, %v", status, err)
	}
	ui.deployments = map[string]deployJob{}
	if _, _, err := ui.remoteRemove(request(), entry); err == nil {
		t.Fatal("the fake server refused the removal, it must be reported")
	}
	if len(ui.deployments) != 0 {
		t.Fatalf("the removal left an operation behind: %v", ui.deployments)
	}
}
