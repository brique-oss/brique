//go:build unix

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/engine/junction"
	securitycatalog "brique_engine/engine/security/catalog"
	securitymanager "brique_engine/engine/security/manager"
	"brique_engine/engine/security/replay"
	"brique_engine/engine/security/secadmin"
	"brique_engine/platform/locking"
	"brique_engine/platform/protectedfile"
)

type coldTestDeployment struct {
	directory, root, machine, runtimeDirectory, image string
	manifest                                          deployment.Manifest
	runtime                                           RuntimeManifest
}

var testDeploymentMaintenance = DeploymentMaintenance{ReadCheckpoint: secadmin.ReadDeploymentCheckpoint}

func setupColdTestDeployment(t *testing.T) coldTestDeployment {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	instance, machine := filepath.Join(directory, "instance"), filepath.Join(directory, "machine")
	root := filepath.Join(instance, "root")
	if err := os.MkdirAll(instance, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(supervisorTestRoot(t), root); err != nil {
		t.Fatal(err)
	}
	identity, err := (&secadmin.Dir{Root: machine}).Init(secadmin.InitOptions{InstanceID: "cold-test"})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := securitycatalog.Build(root)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := securitymanager.Start(securitymanager.Options{SecurityDirectory: machine, RequireReadOnlyKeyFiles: true},
		catalog, junction.NewContextCommRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if err := engine.Close(); err != nil {
		t.Fatal(err)
	}
	runtimeDirectory, runtime, _ := testRuntimePackage(t)
	runtimeDirectory, err = filepath.EvalSymlinks(runtimeDirectory)
	if err != nil {
		t.Fatal(err)
	}
	runtime.Platform = RuntimePlatform{OS: "linux", Arch: "arm64"}
	runtime.EngineBuild.OS, runtime.EngineBuild.Arch = "linux", "arm64"
	runtime.EngineBuild.VCSRevision = strings.Repeat("a", 40)
	runtime.Provenance.VCSRevision = runtime.EngineBuild.VCSRevision
	runtime.Contracts = append(runtime.Contracts, deploymentStateRead, deploymentStateWrite)
	slices.Sort(runtime.Contracts)
	runtime.RuntimeID = runtimeManifestID(runtime)
	writeRuntimeManifest(t, runtimeDirectory, runtime)
	manifest := deployment.Manifest{Format: deployment.Format, Version: deployment.Version, Alias: "cold-test",
		ExpectedPublicKeyFingerprint: identity.MessageKeyID,
		Runtime: deployment.Runtime{Commit: runtime.EngineBuild.VCSRevision, Platform: "linux/arm64",
			ImageDigest: deployment.Digest([]byte("previous")), WrapperManifestDigest: deployment.Digest([]byte("wrappers"))},
		Paths: deployment.Paths{Instance: instance, Security: machine}}
	writeColdTestJSON(t, filepath.Join(directory, "deployment.json"), manifest)
	return coldTestDeployment{directory, root, machine, runtimeDirectory, "example/brique@" + manifest.Runtime.ImageDigest,
		manifest, runtime}
}

func writeColdTestJSON(t *testing.T, file string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (fixture coldTestDeployment) backup(t *testing.T) string {
	t.Helper()
	created, err := testDeploymentMaintenance.CreateColdBackup(fixture.directory, filepath.Join(fixture.directory, "backups"),
		filepath.Join(fixture.runtimeDirectory, RuntimeManifestName), "")
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func reserveColdTestMessage(t *testing.T, machine, number string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(machine, "replay.journal"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := replay.Open(file, replay.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	defer ledger.Close()
	expires := time.Now().Add(time.Minute)
	hash := "bmr1_" + base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	if _, err := ledger.Reserve(replay.Key{AudienceInstanceID: "cold-test", PrincipalID: "partner-a",
		IntentionID: "123e4567-e89b-42d3-a456-42661417400" + number}, hash, expires, expires.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
}

func TestColdBackupRestoresIdentityDataAndRefusesAnOlderReplayCheckpoint(t *testing.T) {
	fixture := setupColdTestDeployment(t)
	for file, data := range map[string]string{
		"instance/.git/HEAD":          "ref: refs/heads/main\n",
		"instance/root/matter.txt":    "durable matter",
		"machine/wrappers/demo/value": "durable wrapper state",
	} {
		name := filepath.Join(fixture.directory, file)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o640)
		if strings.HasPrefix(file, "machine/") {
			mode = 0o600
		}
		if err := os.WriteFile(name, []byte(data), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("matter.txt", filepath.Join(fixture.root, "matter-link")); err != nil {
		t.Fatal(err)
	}
	rootLock, err := locking.AcquireDirectoryLock(fixture.root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := testDeploymentMaintenance.TakeColdCheckpoint(fixture.directory); err == nil {
		t.Fatal("checkpoint accepted the live root")
	}
	_ = rootLock.Close()
	reserveColdTestMessage(t, fixture.machine, "1")
	backup := fixture.backup(t)
	checkpoint, err := testDeploymentMaintenance.TakeColdCheckpoint(fixture.directory)
	if err != nil {
		t.Fatal(err)
	}
	checkpointFile := filepath.Join(fixture.directory, "checkpoint.json")
	writeColdTestJSON(t, checkpointFile, checkpoint)
	runtimeFile := filepath.Join(fixture.runtimeDirectory, RuntimeManifestName)
	target := filepath.Join(fixture.directory, "restored")
	if err := testDeploymentMaintenance.RestoreColdBackup(backup, target, runtimeFile, fixture.image, checkpointFile, restoreAdministration(t)); err != nil {
		t.Fatal(err)
	}
	if restored, err := testDeploymentMaintenance.TakeColdCheckpoint(target); err != nil || restored != checkpoint {
		t.Fatalf("restored checkpoint = %#v, %v", restored, err)
	}
	content, err := os.ReadFile(filepath.Join(target, "instance", "root", "matter-link"))
	if err != nil || string(content) != "durable matter" {
		t.Fatalf("restored checkout link: %q, %v", content, err)
	}
	for _, file := range []string{"instance/.git/HEAD", "instance/root/matter.txt", "machine/wrappers/demo/value"} {
		info, err := os.Stat(filepath.Join(target, file))
		mode := os.FileMode(0o640)
		if strings.HasPrefix(file, "machine/") {
			mode = 0o600
		}
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("restored file metadata %s: %v, %v", file, info, err)
		}
	}
	if marker, err := os.ReadFile(filepath.Join(target, "launcher", firstStartStoppedFile)); err != nil || string(marker) != "stopped\n" {
		t.Fatalf("restored deployment was not left stopped: %q, %v", marker, err)
	}
	archiveFile := filepath.Join(backup, coldBackupArchive)
	info, err := os.Stat(archiveFile)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := os.OpenFile(archiveFile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := archive.WriteString("corrupted"); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	corrupt := filepath.Join(fixture.directory, "corrupt")
	if err := testDeploymentMaintenance.RestoreColdBackup(backup, corrupt, runtimeFile, fixture.image, checkpointFile, restoreAdministration(t)); err == nil {
		t.Fatal("corrupted archive was restored")
	}
	if _, err := os.Stat(corrupt); !os.IsNotExist(err) {
		t.Fatalf("corrupted archive produced a visible restore: %v", err)
	}
	if err := os.Truncate(archiveFile, info.Size()); err != nil {
		t.Fatal(err)
	}
	reserveColdTestMessage(t, fixture.machine, "2")
	later, err := testDeploymentMaintenance.TakeColdCheckpoint(fixture.directory)
	if err != nil || later.ReplayDigest == checkpoint.ReplayDigest {
		t.Fatalf("later replay checkpoint was not captured: %#v, %v", later, err)
	}
	writeColdTestJSON(t, checkpointFile, later)
	stale := filepath.Join(fixture.directory, "stale")
	if err := testDeploymentMaintenance.RestoreColdBackup(backup, stale, runtimeFile, fixture.image, checkpointFile, restoreAdministration(t)); err == nil {
		t.Fatal("stale backup would reopen signed input")
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("refused restore left a deployed directory: %v", err)
	}
	if err := os.Remove(filepath.Join(fixture.machine, "replay.journal")); err != nil {
		t.Fatal(err)
	}
	if _, err := testDeploymentMaintenance.TakeColdCheckpoint(fixture.directory); err == nil {
		t.Fatal("checkpoint accepted a missing replay journal")
	}
}

func TestRuntimeTransitionRecoversBothSelectionsWithoutRestoringReplay(t *testing.T) {
	fixture := setupColdTestDeployment(t)
	storeDirectory := filepath.Join(fixture.directory, "launcher")
	if err := protectedfile.CreateProtectedDirectory(storeDirectory); err != nil {
		t.Fatal(err)
	}
	if err := protectedfile.WriteProtectedFile(storeDirectory, firstStartStoppedFile, []byte("stopped\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	installedRuntime := fixture.runtime
	store := Store{Directory: storeDirectory, InspectPackage: func(context.Context, string) (RuntimeInspection, error) {
		return RuntimeInspection{Directory: fixture.runtimeDirectory, Manifest: installedRuntime, Compatible: true}, nil
	}}
	options := AddOptions{RootPath: fixture.root, SecurityDirectory: fixture.machine, RuntimePath: fixture.runtimeDirectory}
	profile := PreparedProfile{Manifest: fixture.manifest, WrapperManifest: "/opt/brique/wrappers.json"}
	if original, err := store.BootstrapPrepared(context.Background(), profile, options); err != nil || original.Autostart {
		t.Fatalf("prepare previous runtime: %#v, %v", original, err)
	}
	backup := fixture.backup(t)
	candidate := fixture.manifest
	candidate.Runtime.Commit = strings.Repeat("b", 40)
	candidate.Runtime.ImageDigest = deployment.Digest([]byte("candidate"))
	candidateImage := "example/brique@" + candidate.Runtime.ImageDigest
	candidateManifest := filepath.Join(fixture.directory, "candidate.json")
	writeColdTestJSON(t, candidateManifest, candidate)
	candidateRuntime := fixture.runtime
	candidateRuntime.EngineBuild.VCSRevision, candidateRuntime.Provenance.VCSRevision = candidate.Runtime.Commit, candidate.Runtime.Commit
	candidateRuntime.Contracts = append(slices.Clone(candidateRuntime.Contracts), "brique.deployment-state.write/2")
	slices.Sort(candidateRuntime.Contracts)
	candidateRuntime.RuntimeID = runtimeManifestID(candidateRuntime)
	newRuntime := t.TempDir()
	writeRuntimeManifest(t, newRuntime, candidateRuntime)
	check := func() (RuntimeTransition, error) {
		return CheckRuntimeTransition(fixture.directory, candidateManifest, fixture.image, candidateImage,
			filepath.Join(fixture.runtimeDirectory, RuntimeManifestName), filepath.Join(newRuntime, RuntimeManifestName))
	}
	if _, err := check(); err == nil {
		t.Fatal("transition accepted an incompatible writer")
	}
	candidateRuntime.Contracts = slices.DeleteFunc(candidateRuntime.Contracts, func(value string) bool { return value == "brique.deployment-state.write/2" })
	candidateRuntime.RuntimeID = runtimeManifestID(candidateRuntime)
	writeRuntimeManifest(t, newRuntime, candidateRuntime)
	transition, err := check()
	if err != nil {
		t.Fatal(err)
	}
	if err := testDeploymentMaintenance.StageRuntimeTransition(fixture.directory, backup, true, transition); err != nil {
		t.Fatal(err)
	}
	if _, err := store.BootstrapPrepared(context.Background(), profile, options); err == nil {
		t.Fatal("interrupted selection allowed the previous host inputs to boot")
	}
	installedRuntime = candidateRuntime
	next := profile
	next.Manifest = candidate
	if applied, err := store.BootstrapPrepared(context.Background(), next, options); err != nil || applied.Autostart || applied.RuntimeID != candidateRuntime.RuntimeID {
		t.Fatalf("candidate bootstrap = %#v, %v", applied, err)
	}
	if _, err := store.setAutostart(candidate.Alias, true, true); err != nil {
		t.Fatal(err)
	}
	supervisor, err := NewSupervisor(SupervisorOptions{Store: store, RuntimeDirectory: filepath.Join(fixture.directory, "discovery")})
	if err != nil {
		t.Fatal(err)
	}
	if failures := supervisor.StartAutostart(context.Background()); len(failures) != 0 {
		t.Fatalf("pending transition attempted autostart: %v", failures)
	}
	if status, err := supervisor.Status(context.Background(), candidate.Alias); err != nil || status.State != StateStopped {
		t.Fatalf("pending transition started the engine: %#v, %v", status, err)
	}
	if err := os.Remove(filepath.Join(storeDirectory, installedImageFile)); err != nil {
		t.Fatal(err)
	}
	if err := CompleteRuntimeTransition(fixture.directory); err == nil {
		t.Fatal("transition completed after interrupted image reference write")
	}
	reserveColdTestMessage(t, fixture.machine, "1")
	newCheckpoint, err := testDeploymentMaintenance.TakeColdCheckpoint(fixture.directory)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SelectPreviousRuntime(fixture.directory); err != nil {
		t.Fatal(err)
	}
	installedRuntime = fixture.runtime
	if _, err := store.BootstrapPrepared(context.Background(), profile, options); err != nil {
		t.Fatal(err)
	}
	if err := CompleteRuntimeTransition(fixture.directory); err != nil {
		t.Fatal(err)
	}
	if current, err := testDeploymentMaintenance.TakeColdCheckpoint(fixture.directory); err != nil || current != newCheckpoint {
		t.Fatalf("runtime recovery rolled back security state: %#v, %v", current, err)
	}
}
