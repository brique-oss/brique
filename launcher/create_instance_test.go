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
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"brique_engine/contracts/buildinfo"
	"brique_engine/contracts/publication"
	"brique_engine/engine/security/hostdir"
	"brique_engine/engine/security/secadmin"
	"brique_engine/platform/locking"
)

// creationFixture builds a small template, a fake brique-sec (a script that records its
// arguments, or fails) and a fake engine.
func creationFixture(t *testing.T, secScript string) (Store, CreateInstanceOptions, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake brique-sec is a shell script")
	}
	base := t.TempDir()
	keepGoCaches(t)
	t.Setenv("HOME", filepath.Join(base, "home"))
	t.Setenv(hostdir.Environment, "")
	template := filepath.Join(base, "templates", "instance")
	for path, content := range map[string]string{
		"root/context.json":                    `{"brique":{}}`,
		"security/access.json":                 `{"format":"brique-access-source","version":"1","instance_id":"my-brique-instance","policy_id":"main","principals":{}}`,
		"node_modules/x/index.js":              "must not be copied",
		"root/code/wrapper/Cargo.toml":         "[package]",
		"root/code/wrapper/target/release/app": "must not be copied",
		"root/projection/meaning.sqlite":       "must not be copied",
		"root/projection/vocabulary.json":      "must not be copied",
		"wrapper/go/lib/lib.go":                "package lib",
	} {
		full := filepath.Join(template, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	record := filepath.Join(base, "sec-args")
	security := filepath.Join(base, "brique-sec")
	if err := os.WriteFile(security, []byte(strings.ReplaceAll(secScript, "RECORD", record)), 0o755); err != nil {
		t.Fatal(err)
	}
	engine := filepath.Join(base, "brique")
	if err := os.WriteFile(engine, []byte("engine"), 0o755); err != nil {
		t.Fatal(err)
	}
	store := Store{Directory: filepath.Join(base, "launcher"), Inspect: testInspector}
	return store, CreateInstanceOptions{Name: "demo", ParentDirectory: filepath.Join(base, "instances"),
		TemplateDirectory: template, SecurityBinary: security, EnginePath: engine}, record
}

func TestCreateInstanceCopiesTheTemplateInitialisesAndRegisters(t *testing.T) {
	store, options, record := creationFixture(t, "#!/bin/sh\necho \"$@\" >> RECORD\n")
	instance, err := store.CreateInstance(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(options.ParentDirectory, "demo")
	if instance.Alias != "demo" || instance.Supervision != SupervisionManaged {
		t.Fatalf("instance: %+v", instance)
	}
	for _, copied := range []string{"root/context.json", "security/access.json", "root/code/wrapper/Cargo.toml", "wrapper/go/lib/lib.go"} {
		if _, err := os.Stat(filepath.Join(target, copied)); err != nil {
			t.Fatalf("not copied: %s", copied)
		}
	}
	for _, excluded := range []string{"node_modules", "root/code/wrapper/target", "root/projection"} {
		if _, err := os.Stat(filepath.Join(target, excluded)); !os.IsNotExist(err) {
			t.Fatalf("generated path %s should be absent, got %v", excluded, err)
		}
	}
	raw, _ := os.ReadFile(record)
	root := filepath.Join(target, "root")
	want := []string{"--root " + root + " init --instance demo --solo", "--root " + root + " principal add local.ui --kind local"}
	for _, verb := range []string{"read", "write", "create", "call", "control", "define"} {
		want = append(want, "--root "+root+" grant add local.ui "+verb+" /root/**")
	}
	want = append(want, "--root "+root+" apply")
	if strings.TrimSpace(string(raw)) != strings.Join(want, "\n") {
		t.Fatalf("brique-sec calls:\n%s\nwant:\n%s", raw, strings.Join(want, "\n"))
	}
	if registry, err := store.List(); err != nil || len(registry.Instances) != 1 || registry.Instances[0].Alias != "demo" {
		t.Fatalf("registry: %+v %v", registry, err)
	}
}

func TestCreateInstanceRemovesTheFolderWhenInitFails(t *testing.T) {
	store, options, _ := creationFixture(t, "#!/bin/sh\necho 'no luck' >&2\nexit 3\n")
	_, err := store.CreateInstance(context.Background(), options)
	if err == nil || !strings.Contains(err.Error(), "no luck") {
		t.Fatalf("error: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(options.ParentDirectory, "demo")); statErr == nil {
		t.Fatal("the half-created folder was left behind")
	}
	if registry, _ := store.List(); len(registry.Instances) != 0 {
		t.Fatalf("registered after a failure: %+v", registry.Instances)
	}
}

func TestCreateInstanceCanReuseAliasAfterRenameWithSeparateSecurity(t *testing.T) {
	store, options, _ := creationFixture(t, "")
	build := exec.Command("go", "build", "-o", options.SecurityBinary, "../cmd/brique-sec")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build brique-sec: %v\n%s", err, output)
	}
	ctx := t.Context()
	original, err := store.CreateInstance(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	oldMachine, err := hostdir.Default(options.Name)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(oldMachine, secadmin.MessageKeyFile)
	key, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Rename(options.Name, "old-demo"); err != nil {
		t.Fatal(err)
	}
	options.ParentDirectory = filepath.Join(options.ParentDirectory, "others")
	newInstance, err := store.CreateInstance(ctx, options)
	if err != nil {
		t.Fatal(err)
	}
	if id, err := hostdir.InstanceID(newInstance.RootPath); err != nil || id != "demo-2" || newInstance.Alias != "demo" {
		t.Fatalf("new instance alias %q, policy identity %q (%v)", newInstance.Alias, id, err)
	}
	if id, err := hostdir.InstanceID(original.RootPath); err != nil || id != "demo" {
		t.Fatalf("original policy identity %q (%v)", id, err)
	}
	newMachine, err := hostdir.Resolve(newInstance.RootPath, "")
	if err != nil {
		t.Fatal(err)
	}
	if newKey, err := os.ReadFile(filepath.Join(newMachine.Machine, secadmin.MessageKeyFile)); err != nil || bytes.Equal(key, newKey) {
		t.Fatal("the new instance did not receive a separate signing key")
	}
	if still, err := os.ReadFile(keyPath); err != nil || !bytes.Equal(key, still) {
		t.Fatal("the original signing key changed")
	}
}

func TestCreateInstancePreservesTheTemplateOwnerGrants(t *testing.T) {
	store, options, record := creationFixture(t, "#!/bin/sh\necho \"$@\" >> RECORD\n")
	access := filepath.Join(options.TemplateDirectory, "security", "access.json")
	if err := os.WriteFile(access, []byte(
		`{"format":"brique-access-source","version":"1","instance_id":"my-brique-instance","policy_id":"main","principals":{"local.ui":{"kind":"local","grants":[{"read":["/root/**"]}]}}}`,
	), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateInstance(context.Background(), options); err != nil {
		t.Fatal(err)
	}
	calls, err := os.ReadFile(record)
	root := filepath.Join(options.ParentDirectory, options.Name, "root")
	if err != nil || strings.TrimSpace(string(calls)) != "--root "+root+" init --instance demo --solo" {
		t.Fatalf("creation changed the seeded policy: %s (%v)", calls, err)
	}
}

func TestCreateInstanceNeverReusesAFolderNorAcceptsBadNames(t *testing.T) {
	store, options, _ := creationFixture(t, "#!/bin/sh\n")
	existing := filepath.Join(options.ParentDirectory, "demo")
	if err := os.MkdirAll(existing, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(existing, "mine.txt")
	if err := os.WriteFile(keep, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateInstance(context.Background(), options); err == nil {
		t.Fatal("existing folder reused")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("an existing folder was removed")
	}
	for _, name := range []string{"", "Demo", "1demo", "a/b", "..", "my-brique-instance", "a b"} {
		options.Name = name
		if _, err := store.CreateInstance(context.Background(), options); err == nil {
			t.Fatalf("name %q accepted", name)
		}
	}
	options.Name, options.ParentDirectory = "ok", "relative"
	if _, err := store.CreateInstance(context.Background(), options); err == nil {
		t.Fatal("relative parent accepted")
	}
}

func TestWebUICreateIsRefusedWhenUnavailable(t *testing.T) {
	ui, _ := startTestWebUI(t)
	token := strings.SplitN(ui.URL(), "#token=", 2)[1]
	headers := map[string]string{"Content-Type": "application/json"}
	response, _ := webUIRequest(t, ui, "POST", "/api/create-instance", token, headers, `{"name":"demo"}`)
	if response.StatusCode != 409 {
		t.Fatalf("status %d", response.StatusCode)
	}
}

func TestWebUICreatesInBackgroundAndReportsWrapperFailure(t *testing.T) {
	store, options, _ := creationFixture(t, "#!/bin/sh\nexit 0\n")
	root := filepath.Join(options.TemplateDirectory, "root")
	descriptor := `{"brique":{"engine_config":{"execution":{"wrappers":[
		{"wrapper_name":"wrapper","mode":"compiled","build":{"cmd":["sh","-c","while [ ! -f \"$BRIQUE_WRAPPER_BUILD_DIR/continue\" ]; do sleep 0.02; done; printf '#!/bin/sh\\nexit 0\\n' > \"$BRIQUE_WRAPPER_BUILD_DIR/run\"; chmod +x \"$BRIQUE_WRAPPER_BUILD_DIR/run\""],"timeout_ms":5000},"run":{"cmd":["./run"]}},
		{"wrapper_name":"broken","mode":"compiled","build":{"cmd":["sh","-c","echo tool-unavailable >&2; exit 1"]},"run":{"cmd":["./run"]}}
	]}}}}`
	if err := os.WriteFile(filepath.Join(root, "context.json"), []byte(descriptor), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "code", "broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	ui, err := StartWebUI(WebUIOptions{Store: store, DataDirectory: store.Directory, Creation: CreationDefaults{
		Available: true, Parent: options.ParentDirectory, template: options.TemplateDirectory, security: options.SecurityBinary, engine: options.EnginePath,
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ui.Close() })

	decodeJob := func(response *http.Response, raw string) createInstanceJob {
		t.Helper()
		var job createInstanceJob
		if response.StatusCode != 200 || json.Unmarshal([]byte(raw), &job) != nil {
			t.Fatalf("creation returned %d %s", response.StatusCode, raw)
		}
		return job
	}
	headers := map[string]string{"Content-Type": "application/json"}
	job := decodeJob(webUIRequest(t, ui, "POST", "/api/create-instance", ui.token, headers, `{"name":"demo"}`))
	if !job.Running || job.Stage != "copy" {
		t.Fatalf("initial response: %+v", job)
	}
	poll := func(until func(createInstanceJob) bool) createInstanceJob {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for {
			job := decodeJob(webUIRequest(t, ui, "GET", "/api/create-instance/demo", ui.token, nil, ""))
			if until(job) {
				return job
			}
			if !job.Running || time.Now().After(deadline) {
				t.Fatalf("unexpected creation status: %+v", job)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	job = poll(func(job createInstanceJob) bool {
		return job.Current == "/root/wrapper" && isDirectory(filepath.Join(options.ParentDirectory, "demo", "root", "build", "wrapper"))
	})
	if job.Stage != "wrappers" || job.Index != 1 || job.Total != 2 {
		t.Fatalf("build progress: %+v", job)
	}
	if _, err := store.Get("demo"); err == nil {
		t.Fatal("instance was registered before the wrapper preparation ended")
	}
	release := filepath.Join(options.ParentDirectory, "demo", "root", "build", "wrapper", "continue")
	if err := os.WriteFile(release, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	job = poll(func(job createInstanceJob) bool { return !job.Running })
	if job.Result == nil || job.Error != "" || !job.Result.EnvironmentsReady || job.Result.WrapperReady || job.Result.Publication != "skipped" ||
		len(job.Result.Warnings) != 1 || !strings.Contains(job.Result.Warnings[0], "tool-unavailable") {
		t.Fatalf("creation result: %+v (%+v)", job, job.Result)
	}
	if _, err := store.Get("demo"); err != nil {
		t.Fatal(err)
	}
}

func TestWebUICreateFirstPublication(t *testing.T) {
	const descriptor = `{"brique":{"ui_config":{"adapter":"react","root_view":"Home"}}}`
	publicationID := "spub1_" + strings.Repeat("a", 43)
	for _, status := range []string{"published", "failed"} {
		t.Run(status, func(t *testing.T) {
			store, options, _ := creationFixture(t, "#!/bin/sh\nexit 0\n")
			runtimePath, inspectRuntime := testRuntimeInspection(t, buildinfoForTest(), "brt1_"+strings.Repeat("b", 43))
			store.InspectPackage = withWebRuntimeContracts(inspectRuntime)
			store.InspectPublication = func(directory string) (publication.Inspection, error) {
				if _, err := os.Stat(filepath.Join(directory, "index.html")); err != nil {
					return publication.Inspection{}, err
				}
				return publication.Inspection{Directory: directory, PublicationID: publicationID}, nil
			}
			if err := os.WriteFile(filepath.Join(options.TemplateDirectory, "root", "context.json"), []byte(descriptor), 0o644); err != nil {
				t.Fatal(err)
			}
			publisher := filepath.Join(t.TempDir(), "publisher")
			script := "#!/bin/sh\nmkdir \"$5\" && touch \"$5/index.html\" && printf '%s\\n' '{\"publication_id\":\"" + publicationID + "\"}'\n"
			if status == "failed" {
				script = "#!/bin/sh\necho publisher-unavailable >&2\nexit 1\n"
			}
			if err := os.WriteFile(publisher, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			ui, err := StartWebUI(WebUIOptions{Store: store, DataDirectory: store.Directory,
				Creation: CreationDefaults{Available: true, Parent: options.ParentDirectory, template: options.TemplateDirectory, security: options.SecurityBinary, runtime: runtimePath},
				Publish:  PublishTools{Available: true, repository: filepath.Dir(publisher), node: publisher},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = ui.Close() })
			response, raw := webUIRequest(t, ui, "POST", "/api/create-instance", ui.token,
				map[string]string{"Content-Type": "application/json"}, `{"name":"demo"}`)
			if response.StatusCode != 200 {
				t.Fatalf("create returned %d %s", response.StatusCode, raw)
			}
			ui.creationMu.Lock()
			done := ui.creationDone
			ui.creationMu.Unlock()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("creation did not finish")
			}
			response, raw = webUIRequest(t, ui, "GET", "/api/create-instance/demo", ui.token, nil, "")
			var job createInstanceJob
			if response.StatusCode != 200 || json.Unmarshal([]byte(raw), &job) != nil ||
				job.Error != "" || job.Running || job.Result == nil || job.Result.Publication != status {
				t.Fatalf("creation returned %d %s", response.StatusCode, raw)
			}
			instance, err := store.Get("demo")
			if err != nil {
				t.Fatal(err)
			}
			state, _ := ui.publicationState(instance)
			if status == "published" {
				if instance.PublicationID != publicationID || state != "current" || len(job.Result.Warnings) != 0 {
					t.Fatalf("publication not associated: id=%q state=%q result=%+v", instance.PublicationID, state, job.Result)
				}
			} else if instance.PublicationPath != "" || state != "none" || len(job.Result.Warnings) != 1 ||
				!strings.Contains(job.Result.Warnings[0], "publisher-unavailable") {
				t.Fatalf("publication failure not reported: path=%q state=%q result=%+v", instance.PublicationPath, state, job.Result)
			}
		})
	}
}

func TestWebUIActivatesCheckoutInPlace(t *testing.T) {
	store, options, record := creationFixture(t, "#!/bin/sh\necho \"$@\" >> RECORD\n")
	t.Setenv(hostdir.Environment, t.TempDir())
	checkout := t.TempDir()
	root := filepath.Join(checkout, "root")
	for path, content := range map[string]string{
		"root/context.json":    `{"brique":{"ctx_type":"root"}}`,
		".git/HEAD":            "ref: refs/heads/main\n",
		"security/access.json": `{"format":"brique-access-source","version":"1","instance_id":"checkout-identity","policy_id":"main","principals":{"local.ui":{"kind":"local","grants":[]}}}`,
	} {
		full := filepath.Join(checkout, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ui, err := StartWebUI(WebUIOptions{Store: store, DataDirectory: store.Directory, Creation: CreationDefaults{
		ActivationAvailable: true, security: options.SecurityBinary, engine: options.EnginePath,
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ui.Close() })
	body, _ := json.Marshal(map[string]string{"name": "local-alias", "directory": checkout})
	response, raw := webUIRequest(t, ui, "POST", "/api/create-instance", ui.token,
		map[string]string{"Content-Type": "application/json"}, string(body))
	var job createInstanceJob
	if response.StatusCode != 200 || json.Unmarshal([]byte(raw), &job) != nil || !job.Running || job.Stage != "inspect" {
		t.Fatalf("activation returned %d %s", response.StatusCode, raw)
	}
	ui.creationMu.Lock()
	done := ui.creationDone
	ui.creationMu.Unlock()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("activation did not finish")
	}
	response, raw = webUIRequest(t, ui, "GET", "/api/create-instance/local-alias", ui.token, nil, "")
	if response.StatusCode != 200 || json.Unmarshal([]byte(raw), &job) != nil ||
		job.Error != "" || job.Running || job.Result == nil {
		t.Fatalf("activation returned %d %s", response.StatusCode, raw)
	}
	instance, err := store.Get("local-alias")
	canonical, _ := filepath.EvalSymlinks(root)
	if err != nil || instance.RootPath != canonical {
		t.Fatalf("activation registered the wrong folder: %q, %v", instance.RootPath, err)
	}
	args, err := os.ReadFile(record)
	if err != nil || !strings.Contains(string(args), "init --instance checkout-identity --solo") {
		t.Fatalf("activation did not preserve the policy identity: %q, %v", args, err)
	}
	if head, err := os.ReadFile(filepath.Join(checkout, ".git", "HEAD")); err != nil || string(head) != "ref: refs/heads/main\n" {
		t.Fatalf("activation modified the Git metadata: %q, %v", head, err)
	}
	if _, err := os.Stat(filepath.Join(root, "code", "wrapper")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the template contents appeared in the existing checkout")
	}
}

func TestActivateInstancePreservesCheckoutOnFailure(t *testing.T) {
	store, options, record := creationFixture(t, "#!/bin/sh\necho invoked >> RECORD\nexit 1\n")
	host := t.TempDir()
	t.Setenv(hostdir.Environment, host)
	options.ExistingDirectory = options.TemplateDirectory
	root := filepath.Join(options.ExistingDirectory, "root")
	contextFile := filepath.Join(root, "context.json")
	if err := os.WriteFile(contextFile, []byte(`{"brique":{"ctx_type":"root"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	lock, err := locking.AcquireDirectoryLock(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = store.CreateInstance(t.Context(), options)
	_ = lock.Close()
	if err == nil || !strings.Contains(err.Error(), "in use") {
		t.Fatalf("activation should refuse an active root: %v", err)
	}
	bootstrap := filepath.Join(host, secadmin.BootstrapFile)
	if err := os.WriteFile(bootstrap, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateInstance(t.Context(), options); err == nil || !strings.Contains(err.Error(), "local security identity") {
		t.Fatalf("activation should refuse to overwrite a local identity: %v", err)
	}
	if _, err := os.Stat(record); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("BriqueSec was invoked before validating the activation")
	}
	if err := os.Remove(bootstrap); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateInstance(t.Context(), options); err == nil || !strings.Contains(err.Error(), "brique-sec init failed") {
		t.Fatalf("expected a BriqueSec failure: %v", err)
	}
	if _, err := os.Stat(contextFile); err != nil {
		t.Fatalf("activation removed the checkout: %v", err)
	}
}

func TestDetectCreationDefaultsExplainsWhatIsMissing(t *testing.T) {
	defaults := DetectCreationDefaults(filepath.Join(t.TempDir(), "bin", "brique-launcher"))
	if defaults.Available || defaults.Reason == "" {
		t.Fatalf("defaults: %+v", defaults)
	}
}

func TestWebUIRegistersWithTheDefaultEngine(t *testing.T) {
	store, options, _ := creationFixture(t, "#!/bin/sh\n")
	root := filepath.Join(t.TempDir(), "existing", "root")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	ui, err := StartWebUI(WebUIOptions{Store: store, DataDirectory: store.Directory,
		ControlRuntimeDirectory: filepath.Join(store.Directory, "control"),
		Creation:                CreationDefaults{Available: true, engine: options.EnginePath}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ui.Close() })
	token := strings.SplitN(ui.URL(), "#token=", 2)[1]
	headers := map[string]string{"Content-Type": "application/json"}
	response, body := webUIRequest(t, ui, "POST", "/api/instances", token, headers,
		`{"alias":"existing","root":"`+root+`","engine":"","runtime":"","autostart":false}`)
	if response.StatusCode != 200 {
		t.Fatalf("register without choosing an engine: %d %s", response.StatusCode, body)
	}
	want, _ := filepath.EvalSymlinks(options.EnginePath)
	if got, err := store.Get("existing"); err != nil || got.EnginePath != want {
		t.Fatalf("registered: %+v %v", got, err)
	}
}

func TestWebUISetsAutostartOnARegisteredInstance(t *testing.T) {
	store, root, engine := testStore(t)
	if _, err := store.Add(context.Background(), AddOptions{Alias: "demo", RootPath: root, EnginePath: engine}); err != nil {
		t.Fatal(err)
	}
	ui, err := StartWebUI(WebUIOptions{Store: store, DataDirectory: store.Directory,
		ControlRuntimeDirectory: filepath.Join(store.Directory, "control")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ui.Close() })
	token := strings.SplitN(ui.URL(), "#token=", 2)[1]
	headers := map[string]string{"Content-Type": "application/json"}
	if response, body := webUIRequest(t, ui, "POST", "/api/instances/demo/autostart", token, headers, `{"enabled":true}`); response.StatusCode != 200 {
		t.Fatalf("%d %s", response.StatusCode, body)
	}
	if got, _ := store.Get("demo"); !got.Autostart {
		t.Fatal("flag not stored")
	}
	_, body := webUIRequest(t, ui, "GET", "/api/instances", token, nil, "")
	if !strings.Contains(body, `"autostart":true`) {
		t.Fatalf("listing: %s", body)
	}
	if response, _ := webUIRequest(t, ui, "POST", "/api/instances/none/autostart", token, headers, `{"enabled":true}`); response.StatusCode != 400 {
		t.Fatalf("unknown instance: %d", response.StatusCode)
	}
}

func TestCreateInstanceRunsFromARuntimePackageWhenThereIsOne(t *testing.T) {
	store, options, _ := creationFixture(t, "#!/bin/sh\n")
	build := buildinfoForTest()
	runtimePath, inspector := testRuntimeInspection(t, build, "brt1_"+strings.Repeat("b", 43))
	store.InspectPackage = inspector
	options.RuntimePath = runtimePath
	options.EnginePath = ""
	instance, err := store.CreateInstance(context.Background(), options)
	if err != nil {
		t.Fatal(err)
	}
	if instance.RuntimePath != runtimePath || instance.RuntimeID == "" {
		t.Fatalf("the instance does not run from the package: %+v", instance)
	}
}

func TestCurrentRuntimePackageFollowsThePointerOnlyForARealPackage(t *testing.T) {
	repository := t.TempDir()
	if currentRuntimePackage(repository) != "" {
		t.Fatal("a package without a pointer")
	}
	pointer := filepath.Join(repository, "runtime", "CURRENT")
	directory := filepath.Join(repository, "runtime", "20261122t102030z")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pointer, []byte("20261122t102030z\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if currentRuntimePackage(repository) != "" {
		t.Fatal("a directory without a manifest was taken for a package")
	}
	if err := os.WriteFile(filepath.Join(directory, RuntimeManifestName), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(directory)
	if got := currentRuntimePackage(repository); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if err := os.WriteFile(pointer, []byte("../escape\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if currentRuntimePackage(repository) != "" {
		t.Fatal("a pointer that leaves the runtime folder was followed")
	}
}

func buildinfoForTest() buildinfo.Info {
	return buildinfo.Info{Format: buildinfo.Format, EngineVersion: "test", GoVersion: runtime.Version(), OS: runtime.GOOS, Arch: runtime.GOARCH}
}

// The reader, the remote and the architect MCP wrappers run the same program with different settings, and the engine finds the code of a
// wrapper in code/<wrapper name>: the template holds one folder each (a link would not survive the packaging of the extension). Their
// sources must stay the same, except the anchor of the response capacity: each wrapper declares its own (mcp.response,
// mcp.reader.response, mcp.remote.response) in <wrapper name>_response.go. Build outputs left in a folder are not sources and are ignored.
func TestTemplateReaderMCPCodeIsTheArchitectCode(t *testing.T) {
	checkMCPTemplateCopies(t, filepath.Join("..", "templates", "instance", "root", "mcp", "code"))
}

func checkMCPTemplateCopies(t *testing.T, code string) {
	t.Helper()
	architect := mcpTemplateSources(t, filepath.Join(code, "mcp_server_go"))
	anchor, ok := architect["mcp_response.go"]
	if !ok || len(architect) < 2 {
		t.Fatalf("template mcp_server_go has no mcp_response.go or too few sources: %d", len(architect))
	}
	for _, copyName := range []string{"mcp_reader", "mcp_remote"} {
		folder := filepath.Join(code, copyName)
		if info, err := os.Lstat(folder); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			t.Fatalf("%s must be a real folder (%v)", copyName, err)
		}
		sources := mcpTemplateSources(t, folder)
		ownAnchor := copyName + "_response.go"
		wantAnchor := bytes.Replace(anchor, []byte(`name="mcp.response"`), []byte(`name="mcp.`+strings.TrimPrefix(copyName, "mcp_")+`.response"`), 1)
		if bytes.Equal(wantAnchor, anchor) {
			t.Fatal("mcp_response.go no longer declares the mcp.response capacity")
		}
		if !bytes.Equal(sources[ownAnchor], wantAnchor) {
			t.Fatalf("%s/%s must be mcp_response.go with its own response capacity name", copyName, ownAnchor)
		}
		if len(sources) != len(architect) {
			t.Fatalf("%s has %d sources, mcp_server_go %d (copy the folder again)", copyName, len(sources), len(architect))
		}
		for name, content := range architect {
			if name == "mcp_response.go" {
				continue
			}
			if got, present := sources[name]; !present || !bytes.Equal(got, content) {
				t.Fatalf("%s differs between mcp_server_go and %s (copy the folder again)", name, copyName)
			}
		}
	}
}

// mcpTemplateSources reads the Go sources and module files of one MCP wrapper folder.
func mcpTemplateSources(t *testing.T, folder string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatalf("template %s: %v", folder, err)
	}
	sources := map[string][]byte{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !(strings.HasSuffix(name, ".go") || name == "go.mod" || name == "go.sum") {
			continue
		}
		content, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil {
			t.Fatal(err)
		}
		sources[name] = content
	}
	return sources
}

const pythonEnvironmentDescriptor = `{"prepare":{"type":"python-venv","requirements":"requirements.txt"}}`

func TestPrepareEnvironmentsBuildsDeclaredPythonVenv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	instance := t.TempDir()
	for _, name := range []string{"env1", "empty"} {
		if err := os.MkdirAll(filepath.Join(instance, "envs", name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(instance, "envs", "env1", "dependencies.txt"), []byte("websockets\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instance, "envs", "env1", "environment.json"), []byte(`{"prepare":{"type":"python-venv","requirements":"dependencies.txt"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instance, "envs", "empty", "requirements.txt"), []byte("websockets\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	record := filepath.Join(bin, "record")
	// a python3 3.13 that makes the venv it is asked for (its own bin/python repeats the record) and accepts pip
	script := "#!/bin/sh\nif [ \"$1\" = \"-c\" ]; then echo 3.13; exit 0; fi\necho \"$0 $@\" >> " + record + "\nif [ \"$1\" = \"-m\" ] && [ \"$2\" = \"venv\" ]; then mkdir -p \"$3/bin\"; cp \"$0\" \"$3/bin/python\"; fi\n"
	if err := os.WriteFile(filepath.Join(bin, "python3"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/bin:/usr/bin")
	if warnings := PrepareEnvironments(context.Background(), instance); len(warnings) != 0 {
		t.Fatalf("warnings: %v", warnings)
	}
	if _, err := os.Stat(filepath.Join(instance, "envs", "env1", "venv", "bin", "python")); err != nil {
		t.Fatal("the venv was not made")
	}
	if _, err := os.Stat(filepath.Join(instance, "envs", "empty", "venv")); err == nil {
		t.Fatal("a folder without environment.json got a venv")
	}
	raw, _ := os.ReadFile(record)
	if !strings.Contains(string(raw), "-m pip install") || !strings.Contains(string(raw), "-r "+filepath.Join(instance, "envs", "env1", "dependencies.txt")) {
		t.Fatalf("pip was not run on the requirements:\n%s", raw)
	}
}

func TestPrepareEnvironmentsTurnsAFailureIntoAWarningThatSaysWhatToDo(t *testing.T) {
	instance := t.TempDir()
	if err := os.MkdirAll(filepath.Join(instance, "envs", "env1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instance, "envs", "env1", "requirements.txt"), []byte("websockets\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(instance, "envs", "env1", "environment.json"), []byte(pythonEnvironmentDescriptor), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir()) // no python
	warnings := PrepareEnvironments(context.Background(), instance)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "python3 was not found") || !strings.Contains(warnings[0], "-m venv") {
		t.Fatalf("warnings: %v", warnings)
	}
	if len(PrepareEnvironments(context.Background(), t.TempDir())) != 0 {
		t.Fatal("an instance without envs/ has nothing to warn about")
	}
}

func TestPrepareEnvironmentsPreservesExistingVenvOnFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test interpreter is a POSIX script")
	}
	instance := t.TempDir()
	directory := filepath.Join(instance, "envs", "env1")
	venv := filepath.Join(directory, "venv")
	if err := os.MkdirAll(filepath.Join(venv, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{
		"environment.json": pythonEnvironmentDescriptor, "requirements.txt": "example\n", "venv/pyvenv.cfg": "home = /usr/bin\n",
		"venv/bin/python": "#!/bin/sh\necho dependency-failed >&2\nexit 1\n",
	} {
		if err := os.WriteFile(filepath.Join(directory, path), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", t.TempDir())
	warnings := PrepareEnvironments(t.Context(), instance)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "dependency-failed") {
		t.Fatalf("expected a pip error from the existing environment: %v", warnings)
	}
	if _, err := os.Stat(filepath.Join(venv, "bin", "python")); err != nil {
		t.Fatalf("the existing virtual environment was removed: %v", err)
	}
}

func TestPrepareEnvironmentsRunsDeclaredCommandsInOrder(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	instance := t.TempDir()
	for name, descriptor := range map[string]string{
		"custom":  `{"prepare":{"type":"commands","commands":[["sh","-c","printf first > result"],["sh","-c","printf second >> result"]]}}`,
		"failed":  `{"prepare":{"type":"commands","commands":[["sh","-c","exit 1"],["sh","-c","touch unexpected"]]}}`,
		"invalid": `{"prepare":{"type":"commands","commands":[["sh","-c","touch unexpected"],[]]}}`,
	} {
		directory := filepath.Join(instance, "envs", name)
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "environment.json"), []byte(descriptor), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	warnings := PrepareEnvironments(t.Context(), instance)
	if len(warnings) != 2 || !strings.Contains(warnings[0], "failed") || !strings.Contains(warnings[1], "invalid") {
		t.Fatalf("warnings = %v", warnings)
	}
	result, err := os.ReadFile(filepath.Join(instance, "envs", "custom", "result"))
	if err != nil || string(result) != "firstsecond" {
		t.Fatalf("commands did not run in their environment directory in order: %q, %v", result, err)
	}
	for _, name := range []string{"failed", "invalid"} {
		if _, err := os.Stat(filepath.Join(instance, "envs", name, "unexpected")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected command in %s: %v", name, err)
		}
	}
}
