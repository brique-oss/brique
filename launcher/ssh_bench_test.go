/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The SSH bench (review F-19): the remote flows of the Launcher against a real sshd, in a throwaway Linux container,
// with the real ssh client and its host key check. The fake ssh of the unit tests runs the scripts with this
// computer's tools; the bench runs them with those of a Linux server (GNU coreutils, flock), through the quoting and
// the streams of a real SSH session. It needs Docker and runs when BRIQUE_SSH_BENCH=1 (npm run ci sets it).

const sshBenchImage = "brique-ssh-bench:1"

const sshBenchDockerfile = `FROM debian:stable-slim
RUN apt-get update && apt-get install -y --no-install-recommends openssh-server && rm -rf /var/lib/apt/lists/* \
 && useradd --uid 10001 --create-home --shell /bin/sh brique && mkdir -p /run/sshd /home/brique/.ssh /srv \
 && chown brique:brique /home/brique/.ssh /srv && chmod 700 /home/brique/.ssh \
 && printf 'PasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitRootLogin no\n' > /etc/ssh/sshd_config.d/bench.conf
CMD ["/usr/sbin/sshd", "-D", "-e"]
`

type sshBench struct {
	container string
	host      string
}

func startSSHBench(t *testing.T) *sshBench {
	t.Helper()
	if os.Getenv("BRIQUE_SSH_BENCH") != "1" {
		t.Skip("the SSH bench runs with BRIQUE_SSH_BENCH=1 and Docker")
	}
	docker := func(stdin io.Reader, args ...string) string {
		t.Helper()
		command := exec.Command("docker", args...)
		command.Stdin = stdin
		var stderr bytes.Buffer
		command.Stderr = &stderr
		output, err := command.Output()
		if err != nil {
			t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
		}
		return strings.TrimSpace(string(output))
	}
	if exec.Command("docker", "image", "inspect", sshBenchImage).Run() != nil {
		docker(strings.NewReader(sshBenchDockerfile), "build", "-q", "-t", sshBenchImage, "-")
	}
	keys := t.TempDir()
	key := filepath.Join(keys, "id_ed25519")
	if output, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, output)
	}
	container := docker(nil, "run", "-d", "--rm", "-p", "127.0.0.1::22", sshBenchImage)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", container).Run() })
	public, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	docker(bytes.NewReader(public), "exec", "-i", "-u", "brique", container, "sh", "-c", "umask 077; cat > /home/brique/.ssh/authorized_keys")
	address := docker(nil, "port", container, "22")
	port := address[strings.LastIndex(address, ":")+1:]

	// The host key the client trusts is the one sshd has, read inside the container, not over the network.
	hostKey := docker(nil, "exec", container, "cat", "/etc/ssh/ssh_host_ed25519_key.pub")
	fields := strings.Fields(hostKey)
	knownHosts := filepath.Join(keys, "known_hosts")
	if err := os.WriteFile(knownHosts, []byte("brique-bench "+fields[0]+" "+fields[1]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(keys, "config")
	if err := os.WriteFile(config, []byte("Host brique-bench\n  HostName 127.0.0.1\n  Port "+port+"\n  User brique\n  IdentityFile "+key+
		"\n  IdentitiesOnly yes\n  HostKeyAlias brique-bench\n  UserKnownHostsFile "+knownHosts+"\n  GlobalKnownHostsFile /dev/null\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	real, err := exec.LookPath("ssh")
	if err != nil {
		t.Skip("no ssh client")
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nexec "+shellArgument(real)+" -F "+shellArgument(config)+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	bench := &sshBench{container: container, host: "brique-bench"}
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := sshScript(context.Background(), bench.target("/srv"), nil, "true"); err == nil {
			break
		} else if time.Now().After(deadline) {
			t.Fatalf("the bench sshd does not answer: %v", err)
		}
		time.Sleep(300 * time.Millisecond)
	}
	return bench
}

func (bench *sshBench) target(directory string) deploymentTarget {
	return deploymentTarget{Host: bench.host, Directory: directory}
}

// run executes script in the container as the deployment account, for the arrangement and the checks.
func (bench *sshBench) run(t *testing.T, script string) string {
	t.Helper()
	output, err := exec.Command("docker", "exec", "-u", "brique", bench.container, "sh", "-ec", script).CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", script, err, output)
	}
	return strings.TrimSpace(string(output))
}

// deployment makes a registered-looking deployment directory in the container.
func (bench *sshBench) deployment(t *testing.T, name string) remoteDeployment {
	t.Helper()
	directory := "/srv/" + name
	pinned := "bk1_" + strings.Repeat("b", 43)
	bench.run(t, `mkdir -p `+directory+`/backups && cd `+directory+`
printf '{"expected_public_key_fingerprint": "`+pinned+`"}\n' > deployment.json
printf '#!/bin/sh\nexit 0\n' > admin && chmod 700 admin`)
	return remoteDeployment{ID: name, Alias: name, Fingerprint: pinned, deploymentTarget: bench.target(directory)}
}

func TestSSHBench(t *testing.T) {
	bench := startSSHBench(t)
	ctx := context.Background()

	t.Run("arguments arrive as they were sent", func(t *testing.T) {
		args := []string{"two words", `it's "quoted"`, "$HOME and `cmd`", "*", "", "-n"}
		output, err := sshScript(ctx, bench.target("/srv"), nil, `for arg; do printf '[%s]\n' "$arg"; done`, args...)
		if err != nil {
			t.Fatal(err)
		}
		// Every script gets the deployment directory as $1, then the arguments.
		var want strings.Builder
		want.WriteString("[/srv]\n")
		for _, arg := range args {
			want.WriteString("[" + arg + "]\n")
		}
		if string(output) != want.String() {
			t.Fatalf("the destination got\n%s\nwant\n%s", output, want.String())
		}
	})

	t.Run("a deployment that pins another key is refused", func(t *testing.T) {
		entry := bench.deployment(t, "pinned")
		if _, err := sshScript(ctx, entry.target(), nil, "true"); err != nil {
			t.Fatalf("the registered deployment is refused: %v", err)
		}
		other := entry
		other.Fingerprint = "bk1_" + strings.Repeat("c", 43)
		if _, err := sshScript(ctx, other.target(), nil, "touch ran"); err == nil {
			t.Fatal("a script ran on a deployment that pins another key")
		}
		if bench.run(t, "test ! -e /srv/pinned/ran && echo absent") != "absent" {
			t.Fatal("the script ran before the identity check")
		}
	})

	t.Run("a stream arrives whole and a refused one frees its producer", func(t *testing.T) {
		size := 8 << 20
		producer := exec.Command("head", "-c", "8388608", "/dev/zero")
		if err := sshStream(ctx, bench.target("/srv"), producer, `cat > "$1/stream"`); err != nil {
			t.Fatal(err)
		}
		if got := bench.run(t, "wc -c < /srv/stream"); got != "8388608" {
			t.Fatalf("%s bytes arrived, want %d", got, size)
		}
		started := time.Now()
		endless := exec.Command("cat", "/dev/zero")
		if err := sshStream(ctx, bench.target("/srv"), endless, "exit 3"); err == nil {
			t.Fatal("a refused stream succeeded")
		}
		if time.Since(started) > 15*time.Second {
			t.Fatalf("the producer of a refused stream ran %s", time.Since(started))
		}
	})

	t.Run("an installation moves into place and back", func(t *testing.T) {
		bench.run(t, "mkdir -p /srv/.brique-install.bench/instance && rm -rf /srv/installed")
		if _, err := sshScript(ctx, bench.target("/srv/installed"), strings.NewReader("{}\n"), finishInstallation, "/srv/.brique-install.bench"); err != nil {
			t.Fatal(err)
		}
		if bench.run(t, "test -f /srv/installed/deployment.json && test ! -e /srv/.brique-install.bench && echo moved") != "moved" {
			t.Fatal("the stage did not become the deployment")
		}
		if _, err := sshScript(ctx, bench.target("/srv/installed"), strings.NewReader("{}\n"), finishInstallation, "/srv/.brique-install.bench"); err == nil {
			t.Fatal("an installation replaced an existing deployment")
		}
		if _, err := sshScript(ctx, bench.target("/srv/installed"), nil, undoInstallation, "/srv/.brique-install.bench"); err != nil {
			t.Fatal(err)
		}
		if bench.run(t, "test ! -e /srv/installed && test -f /srv/.brique-install.bench/deployment.json && echo back") != "back" {
			t.Fatal("the deployment did not go back to its stage")
		}
	})

	t.Run("the tooling of a stopped update comes back", func(t *testing.T) {
		entry := bench.deployment(t, "tooling")
		bench.run(t, `cd /srv/tooling && mkdir -p deploy proxy host launcher && echo old > deploy/compose.yaml && echo old > proxy/Caddyfile && echo old > host/brique-launcher`)
		if err := keepPreviousTooling(ctx, entry.target()); err != nil {
			t.Fatal(err)
		}
		bench.run(t, `cd /srv/tooling && echo new > deploy/compose.yaml && echo new > proxy/Caddyfile && echo new > host/brique-launcher`)
		restorePreviousTooling(ctx, entry.target())
		if got := bench.run(t, `cd /srv/tooling && cat deploy/compose.yaml proxy/Caddyfile host/brique-launcher | sort -u; test ! -e .tooling-previous`); got != "old" {
			t.Fatalf("after a stopped update the tooling is %q, want the previous one", got)
		}
	})

	t.Run("the server definition arrives whole", func(t *testing.T) {
		entry := bench.deployment(t, "definition")
		bench.run(t, `cd /srv/definition && mkdir -p instance/deploy && printf '{}' > instance/deploy/images.json && head -c 3000000 /dev/urandom > instance/deploy/large`)
		definition, cleanup, err := serverDeploymentDefinition(ctx, entry.target())
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		info, err := os.Stat(filepath.Join(definition, "large"))
		if err != nil || info.Size() != 3000000 {
			t.Fatalf("the definition arrived with %v, %v", info, err)
		}
	})

	t.Run("remove waits for the administration lock and keeps the backups", func(t *testing.T) {
		entry := bench.deployment(t, "removed")
		bench.run(t, `echo world > /srv/removed/backups/b1`)
		holder := exec.Command("docker", "exec", "-u", "brique", bench.container, "flock", "/srv/removed/admin.lock", "sleep", "3")
		if err := holder.Start(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(500 * time.Millisecond)
		started := time.Now()
		output, err := sshScript(ctx, entry.target(), nil, removeRemoteDeployment, "keep")
		_ = holder.Wait()
		if err != nil {
			t.Fatal(err)
		}
		if time.Since(started) < 2*time.Second {
			t.Fatalf("the removal did not wait for the running operation (%s)", time.Since(started))
		}
		kept := strings.TrimSpace(string(output))
		if bench.run(t, "test ! -e /srv/removed && cat "+shellArgument(kept)+"/b1") != "world" {
			t.Fatal("the backups were not kept beside the removed deployment")
		}
	})
}
