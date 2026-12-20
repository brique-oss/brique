/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/platform/protectedfile"
)

// Two deployments of one alias on a server share brique-local/<alias>. The retention of one removes only the images
// labelled with its own project: the active image of the other, and an image built before the label, stay.
func TestRetentionRemovesOnlyTheImagesOfItsOwnDeployment(t *testing.T) {
	directory := retentionDirectory(t)
	if err := protectedfile.CreateProtectedDirectory(filepath.Join(directory, "launcher")); err != nil {
		t.Fatal(err)
	}
	own := deploymentProject("demo", directory)
	other := deploymentProject("demo", "/srv/other")
	id := func(letter string) string { return "sha256:" + strings.Repeat(letter, 64) }
	start := time.Now().Add(-time.Hour)
	type image struct {
		id, project string
		at          time.Duration
	}
	// a is active here; b and c are older images of this deployment; e is the other deployment's, f has no label.
	images := []image{{id("a"), own, 1}, {id("b"), own, 2}, {id("c"), own, 3}, {id("e"), other, 4}, {id("f"), "", 5}}
	var removed []string
	var filters []string
	docker := func(_ context.Context, args ...string) ([]byte, error) {
		switch {
		case len(args) == 5 && args[0] == "image" && args[1] == "inspect" && args[3] == "{{.Id}}":
			if args[4] == "brique-local/demo@"+id("a") {
				return []byte(id("a") + "\n"), nil
			}
			return nil, errors.New("no such image")
		case len(args) == 5 && args[0] == "image" && args[1] == "inspect" && args[3] == "{{.Created}}":
			for _, image := range images {
				if image.id == args[4] {
					return []byte(start.Add(image.at*time.Minute).Format(time.RFC3339Nano) + "\n"), nil
				}
			}
		case args[0] == "image" && args[1] == "ls":
			label := ""
			for index, arg := range args {
				if arg == "--filter" && index+1 < len(args) {
					label = strings.TrimPrefix(args[index+1], "label="+deploymentImageLabel+"=")
					filters = append(filters, args[index+1])
				}
			}
			var lines []string
			for _, image := range images {
				if label == "" || image.project == label {
					lines = append(lines, image.id+" "+image.id[7:19])
				}
			}
			return []byte(strings.Join(lines, "\n") + "\n"), nil
		case len(args) == 2 && args[0] == "rmi":
			removed = append(removed, args[1])
			return nil, nil
		}
		return nil, errors.New("unexpected docker command: " + strings.Join(args, " "))
	}
	manifest := deployment.Manifest{Alias: "demo", Runtime: deployment.Runtime{ImageDigest: id("a")},
		Retention: &deployment.Retention{Images: 2}}
	report, err := applyRetention(context.Background(), directory, filepath.Join(directory, "backups"), manifest, docker)
	if err != nil {
		t.Fatal(err)
	}
	// The active image and the newest other image of this deployment stay; only its oldest other goes.
	want := []string{"brique-local/demo:" + id("b")[7:19]}
	if !slices.Equal(removed, want) || len(report.Warnings) != 0 || !slices.Equal(filters, []string{"label=brique.deployment=" + own}) {
		t.Fatalf("removed = %v, filters = %v, report = %#v, want %v", removed, filters, report, want)
	}
}

// The project of a deployment is the Compose project ./admin runs it as (BRIQUE_PROJECT).
func TestTheImageLabelIsTheComposeProjectOfTheDeployment(t *testing.T) {
	request := deployRequest{deploymentTarget: deploymentTarget{Host: "server", Directory: "/srv/brique/demo"}, Alias: "demo"}
	script := string(deploymentAdminScript(request))
	if !strings.Contains(script, "export BRIQUE_PROJECT="+shellArgument(deploymentProject("demo", "/srv/brique/demo"))+"\n") {
		t.Fatalf("admin script:\n%s", script)
	}
	for name, script := range map[string]string{"build": buildDeploymentImage, "update": rebuildRuntimeImage} {
		if !strings.Contains(script, `--label "brique.deployment=$project"`) {
			t.Fatalf("the %s script does not label its image", name)
		}
	}
	arguments := imageBuildArguments(deploymentImages{Images: map[string]string{}}, t.TempDir(), "linux/arm64", "demo", "demo-1234abcd")
	// buildDeploymentImage reads the project as ${10}: the stage, then these arguments, follow $1.
	if len(arguments) != 8 || arguments[7] != "demo-1234abcd" || !strings.Contains(buildDeploymentImage, "project=${10}") {
		t.Fatalf("arguments = %v", arguments)
	}
}
