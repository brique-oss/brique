package launcher

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveLauncherDeployment deploys an instance over SSH to a Linux host with Docker, named qualification in the ssh
// configuration, through the web API, then drives the remote. The launcher finds the Linux runtime it carries next to
// its bin/ (launcherDirectory), so the test binary is built into such a directory, beside runtime/linux-<arch>:
//
//	node scripts/build-runtime.mjs --output "$dir/runtime/linux-arm64" --prebuilt --target linux/arm64
//	go test -c -o "$dir/bin/launcher.test" ./launcher
//	cd launcher && BRIQUE_TEST_SOURCE=<instance>/root BRIQUE_TEST_TARGET=/srv/<new> \
//	    "$dir/bin/launcher.test" -test.run '^TestLiveLauncherDeployment$' -test.timeout 30m -test.v
func TestLiveLauncherDeployment(t *testing.T) {
	// The image is built on the destination from the instance's deploy/ definition, the one path of the web API.
	root, directory := os.Getenv("BRIQUE_TEST_SOURCE"), os.Getenv("BRIQUE_TEST_TARGET")
	if root == "" || directory == "" {
		t.Skip("requires the isolated SSH and Docker qualification fixture")
	}
	store := Store{Directory: t.TempDir()}
	engine, err := filepath.Abs("../bin/brique")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Add(context.Background(), AddOptions{Alias: "fixture", RootPath: root, EnginePath: engine}); err != nil {
		t.Fatal(err)
	}
	ui, err := StartWebUI(WebUIOptions{Store: store, DataDirectory: store.Directory})
	if err != nil {
		t.Fatal(err)
	}
	defer ui.Close()
	call := func(method, route string, input, output any) {
		t.Helper()
		var body io.Reader
		if input != nil {
			data, _ := json.Marshal(input)
			body = bytes.NewReader(data)
		}
		request, err := http.NewRequest(method, "http://"+ui.Address()+route, body)
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+ui.token)
		request.Header.Set("Content-Type", "application/json")
		response, err := (&http.Client{Timeout: 42 * time.Second}).Do(request)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != 200 {
			t.Fatalf("%s %s: %d %s %v", method, route, response.StatusCode, data, err)
		}
		if err := json.Unmarshal(data, output); err != nil {
			t.Fatalf("%s: %s: %v", route, data, err)
		}
	}
	target := deploymentTarget{Host: "qualification", Directory: directory}
	var check deploymentTargetReview
	call("POST", "/api/instances/fixture/deploy-target", target, &check)
	var job deployJob
	request := deployRequest{deploymentTarget: target, Alias: "launcher-fixture", Platform: check.Platform}
	call("POST", "/api/instances/fixture/deployment", request, &job)
	var previousStep string
	// The first build on a destination compiles the Wrappers there and takes minutes.
	deadline := time.Now().Add(20 * time.Minute)
	for job.Running && time.Now().Before(deadline) {
		time.Sleep(500 * time.Millisecond)
		call("GET", "/api/instances/fixture/deployment", nil, &job)
		if job.Step != previousStep {
			t.Log(job.Step)
			previousStep = job.Step
		}
	}
	if job.Running || job.Error != "" || job.Remote == nil {
		t.Fatalf("deployment did not complete: %+v", job)
	}
	remotePath := "/api/remotes/" + job.Remote.ID
	var list webUIInstances
	call("GET", "/api/instances", nil, &list)
	if len(list.Remotes) != 1 || list.Remotes[0].ID != job.Remote.ID {
		t.Fatalf("remote was not registered: %+v", list.Remotes)
	}
	status := func() Status {
		t.Helper()
		var current Status
		call("GET", remotePath+"/status", nil, &current)
		return current
	}
	// Start and restart run as a job (review F-15): the POST answers the job, which is followed to its end.
	runJob := func(action string) {
		t.Helper()
		var job deployJob
		call("POST", remotePath+"/"+action, struct{}{}, &job)
		for deadline := time.Now().Add(3 * time.Minute); job.Running && time.Now().Before(deadline); {
			time.Sleep(500 * time.Millisecond)
			job = deployJob{}
			call("GET", remotePath+"/"+action, nil, &job)
		}
		if job.Running || job.Error != "" {
			t.Fatalf("%s did not complete: %+v", action, job)
		}
	}
	if current := status(); current.State != StateReady {
		t.Fatalf("remote not ready: %+v", current)
	}
	runJob("restart")
	if current := status(); current.State != StateReady {
		t.Fatalf("remote not ready after restart: %+v", current)
	}
	var current Status
	call("POST", remotePath+"/stop", struct{}{}, &current)
	if current.State != StateStopped {
		t.Fatalf("remote did not stop: %+v", current)
	}
	var output securityResult
	call("POST", remotePath+"/security/doctor", securityForm{}, &output)
	if output.Output == "" {
		t.Fatal("BriqueSec did not respond for a stopped engine")
	}
	call("POST", remotePath+"/security/principal", securityForm{Principal: "local.launcher_qualification", Kind: "local"}, &output)
	call("POST", remotePath+"/security/review", securityForm{}, &output)
	if output.Digest == "" || !strings.Contains(output.Output, "local.launcher_qualification") {
		t.Fatalf("no policy review: %s", output.Output)
	}
	call("POST", remotePath+"/security/apply", securityForm{Digest: output.Digest}, &output)
	runJob("start")
	if current := status(); current.State != StateReady {
		t.Fatalf("remote not ready with reviewed security policy: %+v", current)
	}
	var logs map[string]string
	call("GET", remotePath+"/logs", nil, &logs)
	if _, ok := logs["output"]; !ok {
		t.Fatal("missing logs")
	}
	current = Status{}
	call("POST", remotePath+"/stop", struct{}{}, &current)
	if current.State != StateStopped {
		t.Fatalf("remote did not stop at the end: %+v", current)
	}
	t.Log(fmt.Sprintf("verified %s in %s", check.Platform, check.Directory))
}
