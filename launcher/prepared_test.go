//go:build unix

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"brique_engine/contracts/deployment"
	"brique_engine/contracts/publication"
	"brique_engine/engine/localruntime"
	"brique_engine/engine/security/activation"
	"brique_engine/engine/security/secadmin"
)

func TestPreparedLifecycleKeepsInstalledSelectionAndDesiredState(t *testing.T) {
	ctx := context.Background()
	engine := buildSupervisorTestEngine(t)
	root := supervisorTestRoot(t)
	machine := filepath.Join(t.TempDir(), "machine")
	security := &secadmin.Dir{Root: machine}
	identity, err := security.Init(secadmin.InitOptions{InstanceID: "prepared"})
	if err != nil {
		t.Fatal(err)
	}

	wrapperManifest := filepath.Join(t.TempDir(), "wrappers.json")
	wrapperDigest := deployment.Digest([]byte("test inventory"))
	runtimePath := filepath.Join(t.TempDir(), "runtime")
	runtimeEngine := filepath.Join(runtimePath, "bin", "brique")
	if err := os.MkdirAll(filepath.Dir(runtimeEngine), 0o700); err != nil {
		t.Fatal(err)
	}
	webHost, err := os.ReadFile(buildSupervisorTestWebHost(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimePath, "bin", "brique-web"), webHost, 0o700); err != nil {
		t.Fatal(err)
	}
	publicationStore, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	addPublication := func(asset string) string {
		t.Helper()
		source := supervisorTestPublicationWithAsset(t, asset)
		inspection, err := publication.Inspect(source)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(source, filepath.Join(publicationStore, inspection.PublicationID)); err != nil {
			t.Fatal(err)
		}
		return inspection.PublicationID
	}
	originalPublication := addPublication("export const generation = 1;\n")
	nextPublication := addPublication("export const generation = 2;\n")
	rejectedPublication := addPublication("export const generation = 3;\n")
	// Verify the prepared arguments, then run the native engine. The real
	// prepared loader uses the Linux image's fixed artifact path.
	script := `#!/bin/sh
set -eu
[ "$7" = -web_publication ]
[ "$8" != "$TEST_REJECTED_PUBLICATION" ]
[ "${11}" = -prepared_wrappers ]
[ "${12}" = "$TEST_WRAPPER_MANIFEST" ]
[ "${13}" = -prepared_wrappers_digest ]
[ "${14}" = "$TEST_WRAPPER_DIGEST" ]
[ "${15}" = -expected_security_key ]
exec "$TEST_NATIVE_ENGINE" "$1" "$2" "$3" "$4" "$5" "$6" "$7" "$8" "$9" "${10}" "${15}" "${16}" "${17}" "${18}"
`
	t.Setenv("TEST_NATIVE_ENGINE", engine)
	t.Setenv("TEST_WRAPPER_MANIFEST", wrapperManifest)
	t.Setenv("TEST_WRAPPER_DIGEST", wrapperDigest)
	t.Setenv("TEST_REJECTED_PUBLICATION", filepath.Join(publicationStore, rejectedPublication))
	if err := os.WriteFile(runtimeEngine, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	runtimePath, err = filepath.EvalSymlinks(runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	build, err := testInspector(ctx, runtimeEngine)
	if err != nil {
		t.Fatal(err)
	}
	build.OS, build.Arch, build.VCSRevision = "linux", "arm64", strings.Repeat("a", 40)
	runtimeManifest := RuntimeManifest{
		RuntimeID: "brt1_" + strings.Repeat("a", 43), EngineBuild: build,
		Entrypoints: RuntimeEntrypoints{Engine: "bin/brique"},
		Components:  []RuntimeComponent{{Name: "web-host", Kind: "binary", Path: "bin/brique-web"}},
		Contracts:   []string{"brique.spark-publication/1", "brique.spark-publication/2", "brique.spark-ui-catalog/1", "brique.spark-web-bootstrap/1"},
	}
	writeRuntimeManifest(t, runtimePath, runtimeManifest)
	store := Store{Directory: filepath.Join(t.TempDir(), "launcher"), InspectPackage: func(context.Context, string) (RuntimeInspection, error) {
		return RuntimeInspection{Directory: runtimePath, Compatible: true, Manifest: runtimeManifest}, nil
	}}
	profile := PreparedProfile{
		WrapperManifest:  wrapperManifest,
		PublicationStore: publicationStore,
		Manifest: deployment.Manifest{
			Format: deployment.Format, Version: deployment.Version, Alias: "prepared",
			ExpectedPublicKeyFingerprint: identity.MessageKeyID,
			Runtime: deployment.Runtime{Commit: build.VCSRevision, Platform: "linux/arm64",
				ImageDigest: deployment.Digest([]byte("image")), WrapperManifestDigest: wrapperDigest},
			Paths:       deployment.Paths{Instance: "/srv/brique/prepared/instance", Security: "/srv/brique/prepared/machine", Publication: "/srv/brique/prepared/publication"},
			Publication: &deployment.Publication{Strategy: "prebuilt", Generation: originalPublication},
		},
	}
	options := AddOptions{RootPath: root, SecurityDirectory: machine, RuntimePath: runtimePath}
	instance, err := store.BootstrapPrepared(ctx, profile, options)
	if err != nil || !instance.Autostart {
		t.Fatalf("bootstrap: %#v, %v", instance, err)
	}
	before, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.BootstrapPrepared(ctx, profile, options); err != nil {
		t.Fatal(err)
	}
	after, err := store.List()
	if err != nil || after.Revision != before.Revision {
		t.Fatalf("repeated bootstrap changed the registry: %#v, %v", after, err)
	}
	changed := profile
	changed.Manifest.Runtime.ImageDigest = deployment.Digest([]byte("different image"))
	if _, err := store.BootstrapPrepared(ctx, changed, options); err == nil {
		t.Fatal("bootstrap accepted another image")
	}
	if _, err := store.SetAutostart(instance.Alias, false); !errors.Is(err, errPreparedRegistry) {
		t.Fatalf("unexpected result changing autostart outside the lifecycle: %v", err)
	}

	newSupervisor := func() *Supervisor {
		t.Helper()
		discovery, err := os.MkdirTemp("/tmp", "br-prep-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(discovery) })
		supervisor, err := NewSupervisor(SupervisorOptions{Store: store, RuntimeDirectory: discovery})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = supervisor.Shutdown(ctx) })
		return supervisor
	}
	assertBoot := func(supervisor *Supervisor, expected State) Status {
		t.Helper()
		if failures := supervisor.StartAutostart(ctx); len(failures) != 0 {
			log, _ := store.LatestLog(instance.Alias)
			t.Fatalf("autostart: %v\n%s", failures, log)
		}
		status, err := supervisor.Status(ctx, instance.Alias)
		if err != nil || status.State != expected {
			t.Fatalf("boot status: %#v, %v", status, err)
		}
		return status
	}

	first := newSupervisor()
	initial := assertBoot(first, StateReady)
	if initial.WebURL == "" {
		t.Fatal("original web host did not start")
	}
	if _, err := first.PublishPrepared(ctx, instance.Alias, rejectedPublication); err == nil || !strings.Contains(err.Error(), "previous generation restored") {
		t.Fatalf("rejected publication was not rolled back: %v", err)
	}
	if current, err := store.Get(instance.Alias); err != nil || current.PublicationID != originalPublication {
		t.Fatalf("rejected publication changed the registry: %#v, %v", current, err)
	}
	if current, err := first.PublishPrepared(ctx, instance.Alias, nextPublication); err != nil || current.PublicationID != nextPublication {
		t.Fatalf("valid publication was not selected: %#v, %v", current, err)
	}
	assertSecurity := func(supervisor *Supervisor, operation, generation string) {
		t.Helper()
		descriptor, err := supervisor.discover(instance)
		if err != nil {
			t.Fatal(err)
		}
		response, err := localruntime.CallControl(descriptor, localruntime.ControlRequest{Format: localruntime.LocalControlProtocol,
			Generation: descriptor.Generation, Operation: operation})
		if err != nil || !response.OK || response.Security == nil || response.Security.KeyID != identity.MessageKeyID ||
			response.Security.Generation != generation {
			t.Fatalf("security control %s: %#v, %v", operation, response, err)
		}
	}
	requestNext := func() string {
		t.Helper()
		installed, err := security.Apply(secadmin.ApplyOptions{Force: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := activation.WriteRequest(machine, activation.Request{Generation: installed.Generation, PolicyHash: installed.Hash}); err != nil {
			t.Fatal(err)
		}
		return installed.Generation
	}
	hot := requestNext()
	assertSecurity(first, localruntime.OperationSecurityStatus, identity.Generation)
	assertSecurity(first, localruntime.OperationSecurityActivate, hot)
	restarted, err := first.Restart(ctx, instance.Alias)
	if err != nil || restarted.State != StateReady || restarted.Generation == initial.Generation {
		t.Fatalf("restart: %#v, %v", restarted, err)
	}
	if err := first.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	second := newSupervisor()
	assertBoot(second, StateReady)
	if _, err := second.Stop(ctx, instance.Alias); err != nil {
		t.Fatal(err)
	}
	offline := requestNext()
	lastActive, err := security.ActiveGeneration()
	if err != nil || lastActive == nil || lastActive.Name != hot {
		t.Fatalf("offline apply changed durable activation: %#v, %v", lastActive, err)
	}
	if err := second.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.BootstrapPrepared(ctx, profile, options)
	if err != nil || reopened.Autostart || reopened.PublicationID != nextPublication {
		t.Fatalf("bootstrap after explicit stop: %#v, %v", reopened, err)
	}
	third := newSupervisor()
	assertBoot(third, StateStopped)
	keyFile := filepath.Join(machine, secadmin.MessageKeyFile)
	if err := os.Chmod(keyFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if status, err := third.Start(ctx, instance.Alias); err == nil || status.State != StateFailed {
		t.Fatalf("unsafe signing key permissions allowed readiness: %#v, %v", status, err)
	}
	if err := os.Chmod(keyFile, 0o400); err != nil {
		t.Fatal(err)
	}
	requested, found, err := activation.ReadRequest(machine, nil)
	if err != nil || !found {
		t.Fatalf("offline activation request unavailable: %t, %v", found, err)
	}
	mismatched := requested
	mismatched.PolicyHash = lastActive.Hash
	if err := activation.WriteRequest(machine, mismatched); err != nil {
		t.Fatal(err)
	}
	if status, err := third.Start(ctx, instance.Alias); err == nil || status.State != StateFailed {
		t.Fatalf("security policy unlike the request allowed readiness: %#v, %v", status, err)
	}
	if err := activation.WriteRequest(machine, requested); err != nil {
		t.Fatal(err)
	}
	if status, err := third.Start(ctx, instance.Alias); err != nil || status.State != StateReady {
		t.Fatalf("explicit start: %#v, %v", status, err)
	}
	assertSecurity(third, localruntime.OperationSecurityStatus, offline)
	if err := third.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	assertBoot(newSupervisor(), StateReady)
}
