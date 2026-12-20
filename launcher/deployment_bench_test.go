/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The deployment bench: what the Launcher does to a server, against a throwaway Linux server with Docker
// (Docker-in-Docker and sshd, account 10001) and a throwaway Git origin served over SSH, on a private Docker network.
// The SSH bench covers the remote scripts; this one deploys a real instance with a Web UI and Git and drives it:
// phase 1 is Git (connect, publish the branch, pull, dirty and diverged refusals, push) and the retention of the Web
// publications. It needs Docker, Node, git and ssh, runs when BRIQUE_DEPLOY_BENCH=1, and takes minutes:
//
//	BRIQUE_DEPLOY_BENCH=1 go test -count=1 -timeout 60m -run '^TestDeploymentBench$' -v ./launcher
//
// The server's Docker data stays in the volume brique-deploy-bench-docker between runs, so the images it builds are
// cached; docker volume rm brique-deploy-bench-docker starts from nothing.

const deployBenchServerImage = "brique-deploy-bench-server:1"

const deployBenchServerDockerfile = `FROM docker:29-dind
RUN apk add --no-cache openssh-server coreutils util-linux flock jq tar curl git \
 && adduser -D -u 10001 -s /bin/sh brique && addgroup brique docker \
 && sed -i 's/^brique:!/brique:*/' /etc/shadow \
 && mkdir -p /home/brique/.ssh /srv && chown brique:brique /home/brique/.ssh /srv && chmod 700 /home/brique/.ssh \
 && ssh-keygen -A && printf 'PasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitRootLogin no\n' >> /etc/ssh/sshd_config \
 && printf '/usr/sbin/sshd -e\nexec dockerd-entrypoint.sh dockerd --group docker\n' > /start.sh
ENTRYPOINT ["/bin/sh", "/start.sh"]
`

const deployBenchOriginImage = "brique-deploy-bench-origin:1"

const deployBenchOriginDockerfile = `FROM debian:stable-slim
RUN apt-get update && apt-get install -y --no-install-recommends openssh-server git && rm -rf /var/lib/apt/lists/* \
 && useradd --create-home --shell /bin/sh git && mkdir -p /run/sshd /home/git/.ssh /srv/git \
 && git init -q --bare -b main /srv/git/instance.git && chown -R git:git /home/git/.ssh /srv/git && chmod 700 /home/git/.ssh \
 && printf 'PasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitRootLogin no\n' > /etc/ssh/sshd_config.d/bench.conf
CMD ["/usr/sbin/sshd", "-D", "-e"]
`

const deployBenchDockerVolume = "brique-deploy-bench-docker"

type deployBench struct {
	t         *testing.T
	server    string // container
	origin    string // container
	serverIP  string // on the bench network: the Web UI listens there
	originURL string // the Git origin, by IP: containers in the server's Docker do not resolve the bench network
	originIP  string
	ssh       string // config directory
}

// writeSSHConfig points the bench's ssh at the ports Docker published for the server and the origin, read again
// after the server restarts.
func (bench *deployBench) writeSSHConfig() {
	bench.t.Helper()
	port := func(container string) string {
		published := strings.Split(bench.docker(nil, "port", container, "22"), "\n")[0]
		return published[strings.LastIndex(published, ":")+1:]
	}
	key, knownHosts := filepath.Join(bench.ssh, "id_ed25519"), filepath.Join(bench.ssh, "known_hosts")
	common := "  HostName 127.0.0.1\n  IdentityFile " + key + "\n  IdentitiesOnly yes\n  UserKnownHostsFile " + knownHosts + "\n  GlobalKnownHostsFile /dev/null\n"
	config := "Host deploy-bench\n  Port " + port(bench.server) + "\n  User brique\n  HostKeyAlias deploy-bench\n" + common +
		"Host " + bench.originIP + "\n  Port " + port(bench.origin) + "\n  HostKeyAlias " + bench.originIP + "\n" + common
	if err := os.WriteFile(filepath.Join(bench.ssh, "config"), []byte(config), 0o600); err != nil {
		bench.t.Fatal(err)
	}
}

// waitForServerDocker waits for the server's sshd and Docker to answer.
func (bench *deployBench) waitForServerDocker() {
	bench.t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for {
		if _, err := bench.onServer("docker info >/dev/null"); err == nil {
			return
		} else if time.Now().After(deadline) {
			bench.t.Fatalf("the bench server does not answer with Docker: %v", err)
		}
		time.Sleep(time.Second)
	}
}

func (bench *deployBench) docker(stdin io.Reader, args ...string) string {
	bench.t.Helper()
	command := exec.Command("docker", args...)
	command.Stdin = stdin
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		bench.t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}
	return strings.TrimSpace(string(output))
}

// onServer runs a shell script on the server as the deployment account, over the bench's SSH.
func (bench *deployBench) onServer(script string) (string, error) {
	output, err := exec.Command("ssh", "deploy-bench", script).CombinedOutput()
	return strings.TrimSpace(string(output)), err
}

func (bench *deployBench) mustOnServer(script string) string {
	bench.t.Helper()
	output, err := bench.onServer(script)
	if err != nil {
		bench.t.Fatalf("on the server: %s: %v\n%s", script, err, output)
	}
	return output
}

func runIn(t *testing.T, directory string, name string, args ...string) string {
	t.Helper()
	command := exec.Command(name, args...)
	command.Dir = directory
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v\n%s", name, strings.Join(args, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

func startDeployBench(t *testing.T) *deployBench {
	t.Helper()
	if os.Getenv("BRIQUE_DEPLOY_BENCH") != "1" {
		t.Skip("the deployment bench runs with BRIQUE_DEPLOY_BENCH=1, Docker, Node, git and ssh")
	}
	for _, tool := range []string{"docker", "node", "git", "ssh", "ssh-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Fatalf("the deployment bench needs %s", tool)
		}
	}
	bench := &deployBench{t: t, ssh: t.TempDir()}
	for image, dockerfile := range map[string]string{deployBenchServerImage: deployBenchServerDockerfile, deployBenchOriginImage: deployBenchOriginDockerfile} {
		if exec.Command("docker", "image", "inspect", image).Run() != nil {
			bench.docker(strings.NewReader(dockerfile), "build", "-q", "-t", image, "-")
		}
	}
	network := fmt.Sprintf("brique-deploy-bench-%d", time.Now().UnixNano())
	bench.docker(nil, "network", "create", network)
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", network).Run() })
	bench.server = bench.docker(nil, "run", "-d", "--rm", "--privileged", "--network", network, "-p", "127.0.0.1::22",
		"-v", deployBenchDockerVolume+":/var/lib/docker", deployBenchServerImage)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", bench.server).Run() })
	bench.origin = bench.docker(nil, "run", "-d", "--rm", "--network", network, "-p", "127.0.0.1::22", deployBenchOriginImage)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", bench.origin).Run() })
	address := func(container string) string {
		return bench.docker(nil, "inspect", "-f", "{{(index .NetworkSettings.Networks \""+network+"\").IPAddress}}", container)
	}
	bench.serverIP = address(bench.server)
	bench.originIP = address(bench.origin)
	originIP := bench.originIP
	bench.originURL = "ssh://git@" + originIP + "/srv/git/instance.git"

	key := filepath.Join(bench.ssh, "id_ed25519")
	runIn(t, bench.ssh, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key)
	public, err := os.ReadFile(key + ".pub")
	if err != nil {
		t.Fatal(err)
	}
	bench.docker(bytes.NewReader(public), "exec", "-i", "-u", "brique", bench.server, "sh", "-c", "umask 077; cat > /home/brique/.ssh/authorized_keys")
	bench.docker(bytes.NewReader(public), "exec", "-i", "-u", "git", bench.origin, "sh", "-c", "umask 077; cat > /home/git/.ssh/authorized_keys")
	// Host keys are read inside the containers, never trusted from the network.
	hostKey := func(container string) string {
		fields := strings.Fields(bench.docker(nil, "exec", container, "cat", "/etc/ssh/ssh_host_ed25519_key.pub"))
		return fields[0] + " " + fields[1]
	}
	knownHosts := filepath.Join(bench.ssh, "known_hosts")
	if err := os.WriteFile(knownHosts, []byte("deploy-bench "+hostKey(bench.server)+"\n"+originIP+" "+hostKey(bench.origin)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	bench.writeSSHConfig()
	config := filepath.Join(bench.ssh, "config")
	real, _ := exec.LookPath("ssh")
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte("#!/bin/sh\nexec "+shellArgument(real)+" -F "+shellArgument(config)+" \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	bench.waitForServerDocker()
	// The Docker data volume outlives a run: what an earlier run left running there is removed, its images kept.
	bench.mustOnServer(`ids=$(docker ps -aq); if [ -n "$ids" ]; then docker rm -f $ids >/dev/null; fi; docker volume prune -f >/dev/null`)
	return bench
}

// useBenchRuntime builds the Linux runtime of the server's platform into a launcher directory for this test.
func useBenchRuntime(t *testing.T, platform string) {
	t.Helper()
	repository, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	output := filepath.Join(directory, "runtime", strings.ReplaceAll(platform, "/", "-"))
	runIn(t, repository, "node", "scripts/build-runtime.mjs", "--output", output, "--prebuilt", "--target", platform)
	launcherDirectoryForTests = directory
	t.Cleanup(func() { launcherDirectoryForTests = "" })
}

type benchAPI struct {
	t  *testing.T
	ui *WebUI
}

func (api benchAPI) call(method, route string, input, output any) error {
	api.t.Helper()
	var body io.Reader
	if input != nil {
		data, _ := json.Marshal(input)
		body = bytes.NewReader(data)
	}
	request, err := http.NewRequest(method, "http://"+api.ui.Address()+route, body)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+api.ui.token)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 2 * time.Minute}).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("%s %s: %d %s", method, route, response.StatusCode, data)
	}
	if output == nil {
		return nil
	}
	return json.Unmarshal(data, output)
}

func (api benchAPI) must(method, route string, input, output any) {
	api.t.Helper()
	if err := api.call(method, route, input, output); err != nil {
		api.t.Fatal(err)
	}
}

// job starts a background operation with POST on route and follows it with GET on the same route to its end.
func (api benchAPI) job(route string, input any, limit time.Duration) deployJob {
	api.t.Helper()
	var job deployJob
	api.must("POST", route, input, &job)
	step := job.Step
	api.t.Log(step)
	for deadline := time.Now().Add(limit); job.Running && time.Now().Before(deadline); {
		time.Sleep(time.Second)
		job = deployJob{}
		api.must("GET", route, nil, &job)
		if job.Step != step {
			step = job.Step
			api.t.Log(step)
		}
	}
	if job.Running {
		api.t.Fatalf("%s did not finish in %s: %+v", route, limit, job)
	}
	return job
}

func (api benchAPI) publishLocally(alias string) Instance {
	api.t.Helper()
	instance, err := api.ui.options.Store.Get(alias)
	if err != nil {
		api.t.Fatal(err)
	}
	if err := api.ui.startPublish(instance, true); err != nil {
		api.t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Minute); ; {
		status := api.ui.publisher.status(alias)
		if status.State == "done" {
			break
		}
		if status.State == "failed" || time.Now().After(deadline) {
			api.t.Fatalf("local publication: %+v", status)
		}
		time.Sleep(500 * time.Millisecond)
	}
	instance, err = api.ui.options.Store.Get(alias)
	if err != nil || instance.PublicationID == "" {
		api.t.Fatalf("no publication recorded: %+v %v", instance, err)
	}
	return instance
}

func TestDeploymentBench(t *testing.T) {
	bench := startDeployBench(t)
	repository, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}

	// The local instance: the template, a Git repository whose origin is the bench's, with its Web UI published.
	source := filepath.Join(t.TempDir(), "bench")
	// Copied as the Launcher creates an instance: without the build output of local runs (target/, venv/…).
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := copyTemplate(filepath.Join(repository, "templates", "instance"), source); err != nil {
		t.Fatal(err)
	}
	git := func(directory string, args ...string) string {
		t.Helper()
		return runIn(t, directory, "git", append([]string{"-c", "user.name=Bench", "-c", "user.email=bench@example.invalid",
			"-c", "commit.gpgsign=false"}, args...)...)
	}
	git(source, "init", "-q", "-b", "main")
	git(source, "add", "-A")
	git(source, "commit", "-q", "-m", "Bench instance")
	git(source, "remote", "add", "origin", bench.originURL)
	git(source, "push", "-q", "origin", "main")

	store := Store{Directory: t.TempDir()}
	// The local instance runs from the repository's runtime package, as a published one must.
	localRuntime := currentRuntimePackage(repository)
	if localRuntime == "" {
		t.Fatal("the deployment bench needs the local runtime package: run npm run setup")
	}
	if _, err := store.Add(context.Background(), AddOptions{Alias: "bench", RootPath: filepath.Join(source, "root"),
		RuntimePath: localRuntime}); err != nil {
		t.Fatal(err)
	}
	// The local publication asks the supervisor whether the instance runs: a real one, the instance stopped.
	supervisor, err := NewSupervisor(SupervisorOptions{Store: store, RuntimeDirectory: shortControlDirectory(t)})
	if err != nil {
		t.Fatal(err)
	}
	controlRuntime := shortControlDirectory(t)
	control, err := StartLauncherControl(supervisor, controlRuntime)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = control.Close() })
	ui, err := StartWebUI(WebUIOptions{Store: store, DataDirectory: store.Directory, ControlRuntimeDirectory: controlRuntime,
		Publish: DetectPublishTools(filepath.Join(repository, "bin", "brique-launcher"))})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	api := benchAPI{t: t, ui: ui}
	first := api.publishLocally("bench")

	// Deployment with a private origin on the server's address and Git.
	directory := "/srv/bench"
	target := deploymentTarget{Host: "deploy-bench", Directory: directory}
	var check deploymentTargetReview
	api.must("POST", "/api/instances/bench/deploy-target", target, &check)
	useBenchRuntime(t, check.Platform)
	origin := "https://" + bench.serverIP
	job := api.job("/api/instances/bench/deployment", deployRequest{deploymentTarget: target, Alias: "bench",
		Platform: check.Platform, WebOrigin: origin, BindIP: bench.serverIP}, 40*time.Minute)
	if job.Error != "" || job.Remote == nil {
		t.Fatalf("deployment: %+v", job)
	}
	remote := "/api/remotes/" + job.Remote.ID
	// https is the status code of the Web UI, "000" while nothing answers (curl -w prints it on a refused
	// connection too), so that waiting for the Web UI survives a restart.
	https := func() string {
		code, _ := bench.onServer("curl -ksS -o /dev/null -w '%{http_code}' " + shellArgument(origin+"/") + " 2>/dev/null")
		return code
	}
	if code := https(); code != "200" {
		t.Fatalf("the Web UI answers %s", code)
	}

	// run runs a subtest whose helpers (bench, api and the closures below) report on
	// it rather than on the parent test, which a subtest may not fail.
	subtest := t
	run := func(name string, body func(t *testing.T)) {
		t.Run(name, func(sub *testing.T) {
			bench.t, api.t, subtest = sub, sub, sub
			defer func() { bench.t, api.t, subtest = t, t, t }()
			body(sub)
		})
	}

	run("Git connects with a confirmed host key and a deploy key, and publishes the branch", func(t *testing.T) {
		var state remoteGitState
		api.must("GET", remote+"/git", nil, &state)
		if !state.Enabled || state.Transport != "ssh" || state.Branch != "instance/bench" || state.URL != bench.originURL {
			t.Fatalf("git state = %+v", state)
		}
		api.must("POST", remote+"/git/connect", struct{}{}, &state)
		// The fingerprint the server shows is the one the origin really has.
		want := runIn(t, bench.ssh, "sh", "-c", "docker exec "+bench.origin+" ssh-keygen -l -E sha256 -f /etc/ssh/ssh_host_ed25519_key.pub | awk '{print $2}'")
		if !slices.Contains(state.HostKeys, want) {
			t.Fatalf("host keys to confirm = %v, the origin has %s", state.HostKeys, want)
		}
		api.must("POST", remote+"/git/connect", map[string]string{"host_keys": strings.Join(state.HostKeys, ",")}, &state)
		if !strings.HasPrefix(state.PublicKey, "ssh-ed25519 ") {
			t.Fatalf("no deploy key: %+v", state)
		}
		bench.docker(strings.NewReader(state.PublicKey+"\n"), "exec", "-i", "-u", "git", bench.origin, "sh", "-c", "cat >> /home/git/.ssh/authorized_keys")
		if job := api.job(remote+"/git/publish", struct{}{}, 5*time.Minute); job.Error != "" {
			t.Fatalf("publish branch: %+v", job)
		}
		if heads := git(source, "ls-remote", "origin", "instance/bench"); !strings.Contains(heads, "refs/heads/instance/bench") {
			t.Fatalf("the branch is not on the origin: %q", heads)
		}
	})

	run("pull fast-forwards to the branch and refuses a modified checkout", func(t *testing.T) {
		if job := api.job(remote+"/git/pull", struct{}{}, 10*time.Minute); job.Error != "" || job.Step != "Already up to date with the branch" {
			t.Fatalf("pull of an unchanged branch: %+v", job)
		}
		work := filepath.Join(t.TempDir(), "work")
		git(filepath.Dir(work), "clone", "-q", "-b", "instance/bench", bench.originURL, work)
		if err := os.WriteFile(filepath.Join(work, "root", "bench-notes.md"), []byte("delivered by pull\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		git(work, "add", "root/bench-notes.md")
		git(work, "commit", "-q", "-m", "Bench notes")
		git(work, "push", "-q", "origin", "instance/bench")
		if job := api.job(remote+"/git/pull", struct{}{}, 10*time.Minute); job.Error != "" || job.Step != "Pulled" {
			t.Fatalf("pull: %+v", job)
		}
		if got := bench.mustOnServer("cat " + directory + "/instance/root/bench-notes.md"); got != "delivered by pull" {
			t.Fatalf("pulled file = %q", got)
		}
		var current Status
		api.must("GET", remote+"/status", nil, &current)
		if current.State != StateReady {
			t.Fatalf("not ready after the pull: %+v", current)
		}

		bench.mustOnServer("echo 'changed on the server' >> " + directory + "/instance/root/bench-notes.md")
		git(work, "commit", "-q", "--allow-empty", "-m", "Another delivery")
		git(work, "push", "-q", "origin", "instance/bench")
		if job := api.job(remote+"/git/pull", struct{}{}, 10*time.Minute); !strings.Contains(job.Error, "clean checkout") {
			t.Fatalf("pull of a modified checkout: %+v", job)
		}
		if got := bench.mustOnServer("cat " + directory + "/instance/root/bench-notes.md"); !strings.Contains(got, "changed on the server") {
			t.Fatalf("the refused pull changed the server's file: %q", got)
		}
	})

	run("push sends the server's change and a diverged branch keeps the local commit", func(t *testing.T) {
		// The server's change of the previous subtest is pushed: the branch already has one commit more, so the
		// push is refused and the server keeps its commit.
		job := api.job(remote+"/git/push", map[string]string{"message": "Server notes"}, 10*time.Minute)
		if job.Error == "" {
			t.Fatalf("a push over a diverged branch was accepted: %+v", job)
		}
		if subject := bench.mustOnServer("cd " + directory + "/instance && git log -1 --format=%s"); subject != "Server notes" {
			t.Fatalf("the server's commit is not kept: %q (%s)", subject, job.Error)
		}
		var current Status
		api.must("GET", remote+"/status", nil, &current)
		if current.State != StateReady {
			t.Fatalf("not ready after the refused push: %+v", current)
		}
	})

	run("retention keeps the newest publications, the installed one and the selected one", func(t *testing.T) {
		// A publication is named by its content: each one changes a visible text of the home page.
		portal := filepath.Join(source, "root", "web", "ui", "WebPortal.tsx")
		var published []string
		for index := range 4 {
			raw, err := os.ReadFile(portal)
			if err != nil {
				t.Fatal(err)
			}
			changed := strings.Replace(string(raw), "Choose an application to get started.",
				fmt.Sprintf("Choose an application to get started (bench %d).", index), 1)
			if index > 0 {
				changed = strings.Replace(string(raw), fmt.Sprintf("(bench %d)", index-1), fmt.Sprintf("(bench %d)", index), 1)
			}
			if changed == string(raw) {
				t.Fatal("the home page text to change was not found")
			}
			if err := os.WriteFile(portal, []byte(changed), 0o644); err != nil {
				t.Fatal(err)
			}
			instance := api.publishLocally("bench")
			if job := api.job(remote+"/publish", struct{}{}, 10*time.Minute); job.Error != "" {
				t.Fatalf("remote publish: %+v", job)
			}
			published = append(published, instance.PublicationID)
		}
		if code := https(); code != "200" {
			t.Fatalf("the Web UI answers %s after the publications", code)
		}
		listing := func() []string {
			out := bench.mustOnServer("cd " + directory + "/publication && ls -1")
			return strings.Fields(out)
		}
		if got := listing(); len(got) != 5 {
			t.Fatalf("publications on the server = %v", got)
		}
		report := bench.mustOnServer("cd " + directory + " && ./admin backup create 2>&1 >/dev/null")
		got := listing()
		// Three newest (the last three published, the newest selected) and the one deployment.json names.
		want := append([]string{first.PublicationID}, published[1:]...)
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) || !strings.Contains(report, "removed publication") {
			t.Fatalf("publications kept = %v, want %v\n%s", got, want, report)
		}
		if code := https(); code != "200" {
			t.Fatalf("the Web UI answers %s after the retention", code)
		}
	})

	// Phase 2: lifecycle and security, on the same deployment.
	project := bench.mustOnServer("sed -n \"s/^export BRIQUE_PROJECT='\\(.*\\)'$/\\1/p\" " + directory + "/admin")
	container := func(service string) string {
		return bench.mustOnServer("docker ps -aq --filter label=com.docker.compose.project=" + project +
			" --filter label=com.docker.compose.service=" + service)
	}
	// hostPIDs are the PIDs, on the server, of the processes of the brique container whose command contains match.
	hostPIDs := func(match string) []string {
		return strings.Fields(bench.mustOnServer("docker top " + container("brique") + " -eo pid,args | grep -F -- " +
			shellArgument(match) + " | awk '{print $1}'"))
	}
	killOnServer := func(pid string) { bench.docker(nil, "exec", bench.server, "kill", "-9", pid) }
	status := func() (Status, error) {
		var current Status
		err := api.call("GET", remote+"/status", nil, &current)
		return current, err
	}
	waitFor := func(what string, within time.Duration, accept func() bool) {
		subtest.Helper()
		for deadline := time.Now().Add(within); !accept(); time.Sleep(time.Second) {
			if time.Now().After(deadline) {
				current, err := status()
				subtest.Fatalf("%s: not within %s (status %+v, %v, Web UI %s)", what, within, current, err, https())
			}
		}
	}
	ready := func() bool { current, err := status(); return err == nil && current.State == StateReady }
	served := func() bool { return https() == "200" }
	start := func() deployJob { return api.job(remote+"/start", struct{}{}, 5*time.Minute) }
	stop := func() {
		subtest.Helper()
		var current Status
		api.must("POST", remote+"/stop", struct{}{}, &current)
		if current.State != StateStopped {
			subtest.Fatalf("stop: %+v", current)
		}
	}
	oneEngine := func() {
		subtest.Helper()
		if engines := hostPIDs("bin/brique -root_path"); len(engines) != 1 {
			subtest.Fatalf("engine processes = %v", engines)
		}
	}

	run("the supervisor starts a crashed engine again", func(t *testing.T) {
		before, err := status()
		if err != nil || before.State != StateReady {
			t.Fatalf("status = %+v, %v", before, err)
		}
		killOnServer(hostPIDs("bin/brique -root_path")[0])
		waitFor("the engine started again", 2*time.Minute, func() bool {
			current, err := status()
			return err == nil && current.State == StateReady && current.PID != before.PID
		})
		waitFor("the Web UI answers", time.Minute, served)
		oneEngine()
	})

	run("the Web UI comes back when Docker restarts the brique container on its own", func(t *testing.T) {
		restarts := func() string {
			count, _ := bench.onServer("docker inspect -f '{{.RestartCount}}' " + container("brique"))
			return count
		}
		before := restarts()
		killOnServer(hostPIDs("brique-launcher deployment container serve")[0])
		waitFor("Docker restarting the brique container", 2*time.Minute, func() bool { return restarts() != before })
		waitFor("the instance ready again", 3*time.Minute, ready)
		waitFor("the Web UI answers", 2*time.Minute, served)
		oneEngine()
	})

	run("after a SIGTERM, start brings the instance and the Web UI back", func(t *testing.T) {
		brique := container("brique")
		bench.mustOnServer("docker kill -s TERM " + brique)
		waitFor("the container stopped", 3*time.Minute, func() bool {
			running, _ := bench.onServer("docker inspect -f '{{.State.Running}}' " + brique)
			return running == "false"
		})
		if job := start(); job.Error != "" {
			t.Fatalf("start: %+v", job)
		}
		waitFor("the Web UI answers", 2*time.Minute, served)
		oneEngine()
	})

	run("a host restart starts a running instance again and keeps a stopped one stopped", func(t *testing.T) {
		restartHost := func() {
			bench.docker(nil, "restart", bench.server)
			bench.writeSSHConfig()
			bench.waitForServerDocker()
		}
		restartHost()
		waitFor("the instance ready after the restart", 3*time.Minute, ready)
		waitFor("the Web UI answers", 2*time.Minute, served)
		oneEngine()
		stop()
		restartHost()
		waitFor("the supervisor answers", 3*time.Minute, func() bool { _, err := status(); return err == nil })
		time.Sleep(15 * time.Second)
		if current, err := status(); err != nil || current.State != StateStopped {
			t.Fatalf("a stopped instance after a host restart: %+v, %v", current, err)
		}
		// The proxy says the instance is unavailable (503, Retry-After) rather than a gateway failure (502).
		page, _ := bench.onServer("curl -ksS -i " + shellArgument(origin+"/"))
		if !strings.HasPrefix(page, "HTTP/2 503") || !strings.Contains(strings.ToLower(page), "retry-after: 10") ||
			!strings.Contains(page, "Brique instance unavailable") {
			t.Fatalf("the Web UI of a stopped instance answers:\n%s", page)
		}
		if job := start(); job.Error != "" {
			t.Fatalf("start: %+v", job)
		}
		waitFor("the Web UI answers", 2*time.Minute, served)
	})

	run("a second Compose project on the same deployment does not start", func(t *testing.T) {
		out, err := bench.onServer("cd " + directory + " && eval \"$(grep '^export ' admin)\" && BRIQUE_PROJECT=intruder " +
			"BRIQUE_HOST_LAUNCHER=" + directory + "/host/brique-launcher ./deploy/brique-admin start 2>&1")
		defer bench.onServer(`ids=$(docker ps -aq --filter label=com.docker.compose.project=intruder); ` +
			`if [ -n "$ids" ]; then docker rm -f $ids >/dev/null; fi; docker network rm intruder_default >/dev/null 2>&1; true`)
		if err == nil {
			t.Fatalf("a second project started on the same deployment:\n%s", out)
		}
		if healthy, _ := bench.onServer("docker ps --filter label=com.docker.compose.project=intruder --filter health=healthy -q"); healthy != "" {
			t.Fatalf("a container of the second project is healthy: %s", healthy)
		}
		if !ready() || !served() {
			t.Fatalf("the instance was disturbed by the second project: %s", https())
		}
	})

	run("a signing key readable by others is refused and doctor names it", func(t *testing.T) {
		key := directory + "/machine/keys/message-signer.pem"
		stop()
		bench.mustOnServer("chmod 644 " + key)
		if job := start(); job.Error == "" {
			bench.mustOnServer("chmod 400 " + key)
			t.Fatalf("started with a key readable by others: %+v", job)
		}
		doctor, _ := bench.onServer("cd " + directory + " && ./admin security --offline doctor 2>&1")
		bench.mustOnServer("chmod 400 " + key)
		if !strings.Contains(doctor, "message-signer.pem is accessible by group or others") {
			t.Fatalf("doctor:\n%s", doctor)
		}
		if job := start(); job.Error != "" {
			t.Fatalf("start with the key restored: %+v", job)
		}
		waitFor("the Web UI answers", 2*time.Minute, served)
	})

	run("doctor names a machine directory open to others", func(t *testing.T) {
		// Its files stay protected one by one, so the instance keeps running; doctor reports the directory.
		doctor, _ := bench.onServer("cd " + directory + " && chmod 755 machine && ./admin security --offline doctor 2>&1; chmod 700 machine")
		if !strings.Contains(doctor, "error: the security directory machine/ is accessible by group or others (mode 755)") {
			t.Fatalf("doctor:\n%s", doctor)
		}
	})

	run("a wrong signing key fingerprint is refused when the container starts", func(t *testing.T) {
		manifest := directory + "/deployment.json"
		stop()
		// The file is rewritten in place: the container mounts it. The last character of a key ID carries 2 bits
		// only: A and E keep it a well-formed key ID, so that the refusal is about another key, not the format.
		bench.mustOnServer("cp " + manifest + " /tmp/deployment.good && jq '.expected_public_key_fingerprint |= " +
			"(.[0:-1] + (if endswith(\"A\") then \"E\" else \"A\" end))' /tmp/deployment.good > /tmp/deployment.bad && " +
			"cat /tmp/deployment.bad > " + manifest + " && docker restart " + container("brique") + " >/dev/null")
		job := start()
		// The container names the two key IDs (public values) and the key file to compare with.
		if logs, _ := bench.onServer("docker logs --tail 20 " + container("brique") + " 2>&1"); !strings.Contains(logs, "deployment.json expects signing key") ||
			!strings.Contains(logs, "machine/keys/message-signer.pem") {
			t.Errorf("the refusal does not name the fingerprint:\n%s", logs)
		}
		bench.mustOnServer("cat /tmp/deployment.good > " + manifest + " && docker restart " + container("brique") + " >/dev/null")
		if job.Error == "" {
			t.Fatalf("started with a wrong fingerprint: %+v", job)
		}
		waitFor("the container running", 2*time.Minute, func() bool {
			state, _ := bench.onServer("docker inspect -f '{{.State.Status}}' " + container("brique"))
			return state == "running"
		})
		if job := start(); job.Error != "" {
			t.Fatalf("start with the fingerprint restored: %+v", job)
		}
		waitFor("the Web UI answers", 2*time.Minute, served)
	})

	run("a policy applies online and a secret is added and removed without its value shown", func(t *testing.T) {
		admin := "cd " + directory + " && ./admin security "
		policy := bench.mustOnServer(admin + "principal add local.bench_online --kind local && " + admin + "apply && " + admin + "status")
		var installed, active string
		for _, line := range strings.Split(policy, "\n") {
			if value, found := strings.CutPrefix(line, "Installed generation: "); found {
				installed = value
			}
			if value, found := strings.CutPrefix(line, "Active generation: "); found {
				active = strings.Fields(value)[0]
			}
		}
		if installed == "" || installed == "g000001" || active != installed {
			t.Fatalf("policy status:\n%s", policy)
		}
		const value = "bench-throwaway-secret-value"
		secrets := bench.mustOnServer("cd " + directory + " && printf %s " + value + " | ./admin security secret add bench_secret && " +
			admin + "secret list && " + admin + "secret remove bench_secret && " + admin + "secret list")
		if strings.Contains(secrets, value) || !strings.Contains(secrets, "bench_secret") || !strings.HasSuffix(secrets, "No secret.") {
			t.Fatalf("secrets:\n%s", strings.ReplaceAll(secrets, value, "<value>"))
		}
		if !ready() {
			t.Fatal("the instance is not ready after the policy change")
		}
	})

	// Phase 3: cold backup and restore to a new directory, then the construction checks of the image.
	restored := "/srv/bench-restored"
	// asAdmin runs ./admin of the deployment for the deployment directory given. A restore targets a directory that
	// has no native launcher yet: ./admin takes that of its own deployment.
	asAdmin := func(deploymentDirectory, arguments string) (string, error) {
		return bench.onServer("cd " + directory + " && BRIQUE_DEPLOY_DIR=" + deploymentDirectory + " ./admin " + arguments + " 2>&1")
	}
	activeGeneration := func(deploymentDirectory string) string {
		out, err := asAdmin(deploymentDirectory, "security status")
		for _, line := range strings.Split(out, "\n") {
			// "Last active" while the engine is stopped.
			for _, prefix := range []string{"Active generation: ", "Last active generation: "} {
				if value, found := strings.CutPrefix(line, prefix); found && err == nil {
					return strings.Fields(value)[0]
				}
			}
		}
		subtest.Fatalf("security status of %s: %v\n%s", deploymentDirectory, err, out)
		return ""
	}
	// refused expects a restore to fail with reason and to leave its destination absent.
	refused := func(t *testing.T, backup, checkpoint, destination, reason string) {
		t.Helper()
		out, err := asAdmin(destination, "backup restore "+backup+" "+checkpoint+" --source-stopped")
		if err == nil || !strings.Contains(out, reason) {
			t.Fatalf("restore of %s with %s: %v, want %q:\n%s", backup, checkpoint, err, reason, out)
		}
		if leftover, _ := bench.onServer("ls -d " + destination + " /srv/.brique-restore-* 2>/dev/null"); leftover != "" {
			t.Fatalf("a refused restore left %s", leftover)
		}
	}
	var backup, backupGeneration string

	run("a cold backup of the stopped source restores to a new directory with the same identity", func(t *testing.T) {
		stop()
		backupGeneration = activeGeneration(directory)
		out := bench.mustOnServer("cd " + directory + " && ./admin backup create 2>/dev/null && ./admin backup checkpoint > /tmp/bench-checkpoint.json")
		backup = strings.TrimSpace(out[strings.LastIndex(out, "\n")+1:])
		if !strings.HasPrefix(backup, directory+"/backups/") {
			t.Fatalf("backup create: %s", out)
		}
		if out, err := asAdmin(restored, "backup restore "+backup+" /tmp/bench-checkpoint.json --source-stopped"); err != nil {
			t.Fatalf("restore: %v\n%s", err, out)
		}
		paths := bench.mustOnServer("jq -c .paths " + restored + "/deployment.json")
		if paths != `{"instance":"`+restored+`/instance","security":"`+restored+`/machine","publication":"`+restored+`/publication"}` {
			t.Fatalf("restored paths: %s", paths)
		}
		if marker := bench.mustOnServer("cat " + restored + "/launcher/first-start-stopped"); marker != "stopped" {
			t.Fatalf("first start state: %q", marker)
		}
		// The machine state (keys, policy generations, replay) comes back byte for byte; only names are printed.
		if differs := bench.mustOnServer("cd " + directory + "/machine && find . -type f ! -name .admin.lock | sort | while read -r f; do " +
			"cmp -s \"$f\" " + restored + "/machine/\"$f\" || echo \"$f\"; done"); differs != "" {
			t.Fatalf("restored machine files differ: %s", differs)
		}
		out, err := asAdmin(restored, "backup restore "+backup+" /tmp/bench-checkpoint.json --source-stopped")
		if err == nil || !strings.Contains(out, "destination that does not exist") {
			t.Fatalf("a second restore over the restored directory: %v\n%s", err, out)
		}
	})

	run("an altered backup archive is refused", func(t *testing.T) {
		if backup == "" {
			t.Skip("no backup: the restore case failed")
		}
		bench.mustOnServer("mkdir -m 700 /srv/bench-altered && cp -p " + backup + "/backup.json " + backup + "/state.tar /srv/bench-altered/ && " +
			"size=$(stat -c %s /srv/bench-altered/state.tar) && printf x | dd of=/srv/bench-altered/state.tar bs=1 seek=$((size / 2)) conv=notrunc 2>/dev/null")
		refused(t, "/srv/bench-altered", "/tmp/bench-checkpoint.json", "/srv/bench-from-altered", "backup archive digest mismatch")
	})

	run("a backup older than the source checkpoint is refused", func(t *testing.T) {
		if backup == "" {
			t.Skip("no backup: the restore case failed")
		}
		if job := start(); job.Error != "" {
			t.Fatalf("start: %+v", job)
		}
		bench.mustOnServer("cd " + directory + " && ./admin security principal add local.bench_after_backup --kind local >/dev/null && ./admin security apply >/dev/null")
		stop()
		bench.mustOnServer("cd " + directory + " && ./admin backup checkpoint > /tmp/bench-checkpoint-after.json")
		if same, _ := bench.onServer("cmp -s /tmp/bench-checkpoint.json /tmp/bench-checkpoint-after.json && echo same"); same != "" {
			t.Fatal("the policy change did not advance the source checkpoint")
		}
		refused(t, backup, "/tmp/bench-checkpoint-after.json", "/srv/bench-from-older", "backup differs from the stopped source")
	})

	run("a backup recording another checkpoint than its content is refused", func(t *testing.T) {
		if backup == "" {
			t.Skip("no backup: the restore case failed")
		}
		// The record claims the current source checkpoint; the archive holds the older activation and replay.
		bench.mustOnServer("mkdir -m 700 /srv/bench-forged && cp -p " + backup + "/state.tar /srv/bench-forged/ && " +
			"jq --slurpfile checkpoint /tmp/bench-checkpoint-after.json '.checkpoint = $checkpoint[0]' " + backup + "/backup.json > /srv/bench-forged/backup.json && " +
			"chmod 600 /srv/bench-forged/backup.json")
		refused(t, "/srv/bench-forged", "/tmp/bench-checkpoint-after.json", "/srv/bench-from-forged", "does not match the checkpoint")
	})

	run("the image check refuses a changed launch, an unknown binding and changed prepared files", func(t *testing.T) {
		image := bench.mustOnServer("sed -n \"s/^export BRIQUE_IMAGE='\\(.*\\)'$/\\1/p\" " + directory + "/admin")
		instanceCopy := "/tmp/bench-check/instance"
		bench.mustOnServer("rm -rf /tmp/bench-check && mkdir -p /tmp/bench-check && cp -a " + directory + "/instance " + instanceCopy)
		check := func(change, mounts, want string) {
			t.Helper()
			out, err := bench.onServer(change + " && docker run --rm --network none --user 10001:10001 -v " + instanceCopy +
				":/var/lib/brique/instance:ro " + mounts + " " + shellArgument(image) + " check 2>&1")
			if want == "" {
				if err != nil {
					t.Fatalf("check after %s, expected to pass: %v\n%s", change, err, out)
				}
				return
			}
			if err == nil || !strings.Contains(out, want) {
				t.Fatalf("check after %s: %v, want %q:\n%s", change, err, want, out)
			}
		}
		check("true", "", "")
		llm := instanceCopy + "/root/llm/context.json"
		check("cp -p "+llm+" /tmp/bench-check/llm.json && jq '.brique.engine_config.execution.wrappers[0].run.cmd[1] += \" --changed\"' /tmp/bench-check/llm.json > "+llm,
			"", "differs from the prepared definition")
		bench.mustOnServer("cp -p /tmp/bench-check/llm.json " + llm)
		capacities := instanceCopy + "/root/agentic/memory/capacity"
		check("jq '.brique.cap_name = \"memory.bench_unknown\"' "+capacities+"/memory.read.json > "+capacities+"/memory.bench_unknown.json",
			"", "binding absent from the prepared inventory")
		bench.mustOnServer("rm " + capacities + "/memory.bench_unknown.json")
		// Prepared files of the image, replaced through a read-only mount by a copy with the same mode: unchanged, it
		// passes (the mount itself is not what is refused); changed, it is refused.
		replaced := func(file string, edit func(string) string, want string) {
			t.Helper()
			local := "/tmp/bench-check/" + file[strings.LastIndex(file, "/")+1:]
			extract := "docker run --rm --entrypoint cat " + shellArgument(image) + " " + file + " > " + local +
				" && chmod $(docker run --rm --entrypoint stat " + shellArgument(image) + " -c %a " + file + ") " + local
			check(extract, "-v "+local+":"+file+":ro", "")
			check(extract+" && "+edit(local), "-v "+local+":"+file+":ro", want)
		}
		replaced("/opt/brique/wrappers/python/root/llm/code/llm_core_python/main.py", func(local string) string {
			return "grep -q -x 'import asyncio' " + local + " && sed -i '/^import asyncio$/d' " + local
		}, "python/root/llm/code/llm_core_python/main.py")
		replaced("/opt/brique/wrappers/compiled/client_mcp_gateway/client_mcp_gateway", func(local string) string {
			return "printf x | dd of=" + local + " bs=1 seek=1000 conv=notrunc 2>/dev/null"
		}, "prepared wrapper file digest mismatch")
	})

	run("the restored deployment starts in place of the source with the state of its backup", func(t *testing.T) {
		if backup == "" {
			t.Skip("no backup: the restore case failed")
		}
		// A fresh host: the source's containers are gone, the restored directory takes its place.
		bench.mustOnServer("ids=$(docker ps -aq --filter label=com.docker.compose.project=" + project + "); docker rm -f $ids >/dev/null")
		if out, err := asAdmin(restored, "start"); err != nil {
			t.Fatalf("start of the restored deployment: %v\n%s", err, out)
		}
		waitFor("the Web UI of the restored deployment", 2*time.Minute, served)
		mounts := bench.mustOnServer("docker inspect -f '{{range .Mounts}}{{println .Source}}{{end}}' " + container("brique"))
		for _, mount := range strings.Fields(mounts) {
			if !strings.HasPrefix(mount, restored+"/") {
				t.Fatalf("the restored deployment mounts %s", mount)
			}
		}
		if generation := activeGeneration(restored); generation != backupGeneration {
			t.Fatalf("restored active generation %s, the backup holds %s", generation, backupGeneration)
		}
	})
}
