/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/platform/protectedfile"
)

func retentionDirectory(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

func TestRetentionKeepsTheNewestBackups(t *testing.T) {
	directory := retentionDirectory(t)
	backups := filepath.Join(directory, "backups")
	names := []string{
		"20261201T100000Z-1", "20261202T100000Z-2", "20261203T100000Z-3", "20261204T100000Z-4",
		"20261205T100000Z-5", "20261206T100000Z-6", "20261207T100000Z-7",
	}
	others := []string{".creating-20261208T100000Z-8", "notes"}
	for _, name := range append(slices.Clone(names), others...) {
		if err := os.MkdirAll(filepath.Join(backups, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	manifest := deployment.Manifest{Retention: &deployment.Retention{Backups: 3}}
	report, err := applyRetention(context.Background(), directory, backups, manifest, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Backups) != 4 || len(report.Warnings) != 0 {
		t.Fatalf("report = %#v", report)
	}
	for index, name := range names {
		_, err := os.Stat(filepath.Join(backups, name))
		if kept := index >= len(names)-3; kept != (err == nil) {
			t.Fatalf("backup %s kept = %v, want %v", name, err == nil, kept)
		}
	}
	for _, name := range others {
		if _, err := os.Stat(filepath.Join(backups, name)); err != nil {
			t.Fatalf("retention removed %s: %v", name, err)
		}
	}
}

func TestRetentionWaitsForAPendingTransition(t *testing.T) {
	for _, pending := range []string{runtimeTransitionFile, gitTransitionFile} {
		directory := retentionDirectory(t)
		backups := filepath.Join(directory, "backups")
		for _, name := range []string{"20261201T100000Z-1", "20261202T100000Z-2"} {
			if err := os.MkdirAll(filepath.Join(backups, name), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(directory, "launcher"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "launcher", pending), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest := deployment.Manifest{Retention: &deployment.Retention{Backups: 1}}
		if _, err := applyRetention(context.Background(), directory, backups, manifest, nil); err == nil {
			t.Fatalf("retention ran during a pending %s", pending)
		}
		if _, err := os.Stat(filepath.Join(backups, "20261201T100000Z-1")); err != nil {
			t.Fatalf("retention removed a backup during a pending %s", pending)
		}
	}
}

func TestRetentionKeepsTheSelectedPublications(t *testing.T) {
	root := retentionDirectory(t)
	generation := func(index int) string { return "spub1_" + strings.Repeat(string(rune('a'+index)), 43) }
	start := time.Now().Add(-time.Hour)
	for index := range 6 {
		path := filepath.Join(root, generation(index))
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		at := start.Add(time.Duration(index) * time.Minute)
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	manifest := deployment.Manifest{Paths: deployment.Paths{Publication: root},
		Publication: &deployment.Publication{Generation: generation(0)}}
	var report RetentionReport
	removed := pruneDeploymentPublications(manifest, map[string]bool{generation(1): true}, 3, &report)
	if len(removed) != 1 || removed[0] != filepath.Join(root, generation(2)) || len(report.Warnings) != 0 {
		t.Fatalf("removed = %v, report = %#v", removed, report)
	}
	for index := range 6 {
		if _, err := os.Stat(filepath.Join(root, generation(index))); (err == nil) != (index != 2) {
			t.Fatalf("publication %d presence = %v", index, err == nil)
		}
	}
}

// fakeDocker answers the docker commands retention uses, from images by id: their tags and creation times.
type fakeImage struct {
	tags    []string
	created time.Time
}

func fakeDocker(images map[string]fakeImage, references map[string]string, removed *[]string) DockerRunner {
	return func(_ context.Context, args ...string) ([]byte, error) {
		switch {
		case len(args) == 5 && args[0] == "image" && args[1] == "inspect" && args[3] == "{{.Id}}":
			if id, ok := references[args[4]]; ok {
				return []byte(id + "\n"), nil
			}
			return nil, errors.New("no such image")
		case len(args) == 5 && args[0] == "image" && args[1] == "inspect" && args[3] == "{{.Created}}":
			return []byte(images[args[4]].created.Format(time.RFC3339Nano) + "\n"), nil
		case len(args) == 8 && args[0] == "image" && args[1] == "ls" && args[3] == "--filter":
			var lines []string
			for id, image := range images {
				for _, tag := range image.tags {
					lines = append(lines, id+" "+tag)
				}
			}
			return []byte(strings.Join(lines, "\n") + "\n"), nil
		case len(args) == 2 && args[0] == "rmi":
			*removed = append(*removed, args[1])
			return nil, nil
		}
		return nil, errors.New("unexpected docker command: " + strings.Join(args, " "))
	}
}

func TestRetentionKeepsTheActiveAndThePreviousImage(t *testing.T) {
	directory := retentionDirectory(t)
	store := filepath.Join(directory, "launcher")
	if err := protectedfile.CreateProtectedDirectory(store); err != nil {
		t.Fatal(err)
	}
	id := func(index int) string { return "sha256:" + strings.Repeat(string(rune('a'+index)), 64) }
	reference := func(index int) string { return "brique-local/demo@" + id(index) }
	start := time.Now().Add(-time.Hour)
	images := map[string]fakeImage{}
	references := map[string]string{}
	for index := range 5 {
		images[id(index)] = fakeImage{[]string{id(index)[7:19]}, start.Add(time.Duration(index) * time.Minute)}
		references[reference(index)] = id(index)
	}
	// The active image is the oldest, the previous one the next: the newest others fill the remaining place.
	if err := protectedfile.WriteProtectedFile(store, installedImageFile, []byte(reference(0)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := protectedfile.WriteProtectedFile(store, previousImageFile, []byte(reference(1)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var removed []string
	manifest := deployment.Manifest{Alias: "demo", Retention: &deployment.Retention{Images: 3}}
	report, err := applyRetention(context.Background(), directory, filepath.Join(directory, "backups"), manifest,
		fakeDocker(images, references, &removed))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"brique-local/demo:" + id(3)[7:19], "brique-local/demo:" + id(2)[7:19]}
	if !slices.Equal(removed, want) || !slices.Equal(report.Images, want) || len(report.Warnings) != 0 {
		t.Fatalf("removed = %v, report = %#v, want %v", removed, report, want)
	}
}

func TestRetentionRemovesNoImageWithoutTheActiveOne(t *testing.T) {
	directory := retentionDirectory(t)
	store := filepath.Join(directory, "launcher")
	if err := protectedfile.CreateProtectedDirectory(store); err != nil {
		t.Fatal(err)
	}
	active := "brique-local/demo@sha256:" + strings.Repeat("a", 64)
	if err := protectedfile.WriteProtectedFile(store, installedImageFile, []byte(active+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	images := map[string]fakeImage{}
	for index, letter := range []string{"b", "c", "d", "e"} {
		images["sha256:"+strings.Repeat(letter, 64)] = fakeImage{[]string{strings.Repeat(letter, 12)}, time.Now().Add(time.Duration(index) * time.Minute)}
	}
	var removed []string
	manifest := deployment.Manifest{Alias: "demo"}
	report, err := applyRetention(context.Background(), directory, filepath.Join(directory, "backups"), manifest,
		fakeDocker(images, map[string]string{}, &removed))
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 0 || len(report.Warnings) != 1 {
		t.Fatalf("removed = %v, report = %#v", removed, report)
	}
}

func TestACompletedSwitchRemembersThePreviousImage(t *testing.T) {
	store := filepath.Join(retentionDirectory(t), "launcher")
	if err := protectedfile.CreateProtectedDirectory(store); err != nil {
		t.Fatal(err)
	}
	transition := RuntimeTransition{Previous: RuntimeSelection{Image: "brique-local/demo@sha256:" + strings.Repeat("a", 64)},
		Candidate: RuntimeSelection{Image: "brique-local/demo@sha256:" + strings.Repeat("b", 64)}, Selected: "previous"}
	if err := rememberPreviousImage(store, transition); err != nil {
		t.Fatal(err)
	}
	if _, err := readImageReference(store, previousImageFile); err == nil {
		t.Fatal("a return to the previous image recorded the failed candidate as previous")
	}
	transition.Selected = "candidate"
	if err := rememberPreviousImage(store, transition); err != nil {
		t.Fatal(err)
	}
	if previous, err := readImageReference(store, previousImageFile); err != nil || previous != transition.Previous.Image {
		t.Fatalf("previous image = %q, %v", previous, err)
	}
}

func TestRemoveFromServerCanKeepTheBackups(t *testing.T) {
	// The removal holds the administration lock with flock, which macOS lacks: there, one that takes it at once. The
	// wait for a running operation is checked against a Linux server by the SSH bench.
	if _, err := exec.LookPath("flock"); err != nil {
		bin := t.TempDir()
		if err := os.WriteFile(filepath.Join(bin, "flock"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	for _, keep := range []bool{true, false} {
		work := retentionDirectory(t)
		directory := filepath.Join(work, "demo")
		if err := os.MkdirAll(filepath.Join(directory, "backups", "20261201T100000Z-1"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "deployment.json"), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(directory, "admin"), []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		argument := ""
		if keep {
			argument = "keep"
		}
		output, err := exec.Command("sh", "-c", deploymentSSHCommand(removeRemoteDeployment, directory, argument)).Output()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(directory); !os.IsNotExist(err) {
			t.Fatalf("keep=%v: the deployment directory is still there: %v", keep, err)
		}
		kept := strings.TrimSpace(string(output))
		if !keep {
			if kept != "" {
				t.Fatalf("removal without keep reported %q", kept)
			}
			continue
		}
		if !strings.HasPrefix(kept, directory+"-backups-") {
			t.Fatalf("kept backups reported at %q", kept)
		}
		if _, err := os.Stat(filepath.Join(kept, "20261201T100000Z-1")); err != nil {
			t.Fatalf("the kept backups lost their content: %v", err)
		}
	}
}
