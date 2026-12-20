/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/platform/protectedfile"
)

// Before its first runtime switch, a deployment installed by the Launcher has no launcher/image-reference: its active
// image is the one deployment.json names, brique-local/<alias>@<runtime.image_digest>, as Update reads it.
func TestRetentionBeforeAnySwitchKeepsTheImageOfTheDeployment(t *testing.T) {
	directory := retentionDirectory(t)
	if err := protectedfile.CreateProtectedDirectory(filepath.Join(directory, "launcher")); err != nil {
		t.Fatal(err)
	}
	id := func(index int) string { return "sha256:" + strings.Repeat(string(rune('a'+index)), 64) }
	start := time.Now().Add(-time.Hour)
	images := map[string]fakeImage{}
	references := map[string]string{}
	for index := range 4 {
		images[id(index)] = fakeImage{[]string{id(index)[7:19]}, start.Add(time.Duration(index) * time.Minute)}
		references["brique-local/demo@"+id(index)] = id(index)
	}
	// The installed image is the oldest: it stays, with the newest other, and the two between are removed.
	manifest := deployment.Manifest{Alias: "demo", Runtime: deployment.Runtime{ImageDigest: id(0)},
		Retention: &deployment.Retention{Images: 2}}
	var removed []string
	report, err := applyRetention(context.Background(), directory, filepath.Join(directory, "backups"), manifest,
		fakeDocker(images, references, &removed))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"brique-local/demo:" + id(2)[7:19], "brique-local/demo:" + id(1)[7:19]}
	if !slices.Equal(removed, want) || !slices.Equal(report.Images, want) || len(report.Warnings) != 0 {
		t.Fatalf("removed = %v, report = %#v, want %v", removed, report, want)
	}
}

// An image the deployment names but Docker does not hold under brique-local/<alias> (made by hand, from a registry)
// is not known as active: nothing is removed.
func TestRetentionBeforeAnySwitchRemovesNothingWithoutTheImageOfTheDeployment(t *testing.T) {
	directory := retentionDirectory(t)
	if err := protectedfile.CreateProtectedDirectory(filepath.Join(directory, "launcher")); err != nil {
		t.Fatal(err)
	}
	images := map[string]fakeImage{}
	for index, letter := range []string{"b", "c", "d"} {
		images["sha256:"+strings.Repeat(letter, 64)] = fakeImage{[]string{strings.Repeat(letter, 12)}, time.Now().Add(time.Duration(index) * time.Minute)}
	}
	for _, digest := range []string{"", "sha256:" + strings.Repeat("a", 64)} {
		manifest := deployment.Manifest{Alias: "demo", Runtime: deployment.Runtime{ImageDigest: digest}}
		var removed []string
		report, err := applyRetention(context.Background(), directory, filepath.Join(directory, "backups"), manifest,
			fakeDocker(images, map[string]string{}, &removed))
		if err != nil {
			t.Fatal(err)
		}
		if len(removed) != 0 || len(report.Warnings) != 1 {
			t.Fatalf("digest %q: removed = %v, report = %#v", digest, removed, report)
		}
	}
}
