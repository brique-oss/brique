/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/contracts/publication"
	"brique_engine/platform/protectedfile"
)

// Retention of a deployed instance (engine/README.md, "Retention on the server"): after a backup, a runtime switch
// or a git pull, ./admin removes what the deployment no longer needs, within the counts of deployment.json
// "retention". What is in use is always kept: the selected publication, the active image and the previous one.

// deploymentImageLabel names, on the images a deployment builds, the deployment they belong to: its Compose project,
// deploymentProject. Two deployments of one alias on a server share brique-local/<alias>; the label keeps them apart.
const deploymentImageLabel = "brique.deployment"

// deploymentProject is the Compose project of the deployment of alias at directory (BRIQUE_PROJECT of ./admin).
func deploymentProject(alias, directory string) string {
	return alias + "-" + deployment.Digest([]byte(directory))[7:15]
}

// previousImageFile records the image a completed runtime switch left, so a later retention keeps it for a return.
const previousImageFile = "previous-image-reference"

var coldBackupName = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z-[0-9A-Za-z]+$`)

// DockerRunner runs the docker command of the host and returns its standard output.
type DockerRunner func(ctx context.Context, args ...string) ([]byte, error)

// HostDocker is the docker command of the host.
func HostDocker(ctx context.Context, args ...string) ([]byte, error) {
	return exec.CommandContext(ctx, "docker", args...).Output()
}

// RetentionReport lists what a retention removed, and what it could not remove.
type RetentionReport struct {
	Backups      []string
	Publications []string
	Images       []string
	Warnings     []string
}

// ApplyDeploymentRetention prunes the cold backups of backupDirectory, the publication generations and the runtime
// images of the deployment in directory. A pending runtime switch or git pull leaves everything in place: its
// recovery needs the backup, the publication and the image it recorded.
func ApplyDeploymentRetention(ctx context.Context, directory, backupDirectory string, docker DockerRunner) (RetentionReport, error) {
	manifest, err := deploymentOnHost(directory)
	if err != nil {
		return RetentionReport{}, err
	}
	if !filepath.IsAbs(backupDirectory) || filepath.Clean(backupDirectory) != backupDirectory {
		return RetentionReport{}, errors.New("backup directory must be canonical and absolute")
	}
	return applyRetention(ctx, directory, backupDirectory, manifest, docker)
}

func applyRetention(ctx context.Context, directory, backupDirectory string, manifest deployment.Manifest, docker DockerRunner) (RetentionReport, error) {
	store := filepath.Join(directory, "launcher")
	for _, pending := range []string{runtimeTransitionFile, gitTransitionFile} {
		if _, err := os.Lstat(filepath.Join(store, pending)); !errors.Is(err, os.ErrNotExist) {
			return RetentionReport{}, errors.New("a transition is pending: retention waits for its completion or recovery")
		}
	}
	kept := manifest.Kept()
	var report RetentionReport
	report.Backups = pruneColdBackups(backupDirectory, kept.Backups, &report)
	if registry, err := (Store{Directory: store}).List(); err != nil {
		report.Warnings = append(report.Warnings, "publications: the launcher registry is unreadable, none removed")
	} else {
		selected := map[string]bool{}
		for _, instance := range registry.Instances {
			selected[instance.PublicationID] = true
		}
		report.Publications = pruneDeploymentPublications(manifest, selected, kept.Publications, &report)
	}
	report.Images = pruneImages(ctx, store, deploymentProject(manifest.Alias, directory), manifest, kept.Images, docker, &report)
	return report, nil
}

// pruneColdBackups keeps the newest backups: their names begin with their UTC creation time. Backups being created
// (.creating-*) and anything else in the directory are left alone.
func pruneColdBackups(backupDirectory string, keep int, report *RetentionReport) []string {
	entries, err := os.ReadDir(backupDirectory)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		report.Warnings = append(report.Warnings, "backups: "+err.Error())
		return nil
	}
	var names []string
	for _, entry := range entries {
		if entry.Type().IsDir() && coldBackupName.MatchString(entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	var removed []string
	for _, name := range names[min(keep, len(names)):] {
		path := filepath.Join(backupDirectory, name)
		if err := os.RemoveAll(path); err != nil {
			report.Warnings = append(report.Warnings, "backup "+name+": "+err.Error())
			continue
		}
		removed = append(removed, path)
	}
	return removed
}

// pruneDeploymentPublications keeps the newest publication generations, the one deployment.json names and the one the
// launcher registry selects (selected). A publication store holding a single publication at its root is not a history.
func pruneDeploymentPublications(manifest deployment.Manifest, selected map[string]bool, keep int, report *RetentionReport) []string {
	root := manifest.Paths.Publication
	if root == "" || manifest.Publication == nil {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(root, publication.ManifestName)); !errors.Is(err, os.ErrNotExist) {
		return nil
	}
	protected := map[string]bool{manifest.Publication.Generation: true}
	for generation := range selected {
		protected[generation] = true
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		report.Warnings = append(report.Warnings, "publications: "+err.Error())
		return nil
	}
	type generation struct {
		name     string
		modified time.Time
	}
	var generations []generation
	for _, entry := range entries {
		if !entry.Type().IsDir() || !publicationIDPattern.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			continue
		}
		generations = append(generations, generation{entry.Name(), info.ModTime()})
	}
	sort.SliceStable(generations, func(i, j int) bool { return generations[i].modified.After(generations[j].modified) })
	var removed []string
	for index, candidate := range generations {
		if index < keep || protected[candidate.name] {
			continue
		}
		path := filepath.Join(root, candidate.name)
		if err := os.RemoveAll(path); err != nil {
			report.Warnings = append(report.Warnings, "publication "+candidate.name+": "+err.Error())
			continue
		}
		removed = append(removed, path)
	}
	return removed
}

// pruneImages keeps the active image, the previous one and the newest others of brique-local/<alias> up to keep
// images. Only the images labelled with project are this deployment's: an image of another deployment of the same
// alias, or one built before the label, is never removed. Their tags are removed without force: Docker refuses an
// image a container still uses.
func pruneImages(ctx context.Context, store, project string, manifest deployment.Manifest, keep int, docker DockerRunner, report *RetentionReport) []string {
	if docker == nil {
		return nil
	}
	repository := "brique-local/" + manifest.Alias
	imageID := func(reference string) (string, error) {
		raw, err := docker(ctx, "image", "inspect", "--format", "{{.Id}}", reference)
		return strings.TrimSpace(string(raw)), err
	}
	active, err := activeImageReference(store, manifest)
	if err != nil || active == "" {
		report.Warnings = append(report.Warnings, "images: the installed image reference is unreadable, none removed")
		return nil
	}
	activeID, err := imageID(active)
	if err != nil || activeID == "" {
		report.Warnings = append(report.Warnings, "images: the active image is not in Docker, none removed")
		return nil
	}
	protected := map[string]bool{activeID: true}
	if previous, err := readImageReference(store, previousImageFile); err == nil && previous != "" {
		if previousID, err := imageID(previous); err == nil && previousID != "" {
			protected[previousID] = true
		}
	}
	raw, err := docker(ctx, "image", "ls", "--no-trunc", "--filter", "label="+deploymentImageLabel+"="+project,
		"--format", "{{.ID}} {{.Tag}}", repository)
	if err != nil {
		report.Warnings = append(report.Warnings, "images: "+err.Error())
		return nil
	}
	tags := map[string][]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		id, tag, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || !strings.HasPrefix(id, "sha256:") {
			continue
		}
		if _, seen := tags[id]; !seen {
			tags[id] = nil
		}
		if tag != "" && tag != "<none>" {
			tags[id] = append(tags[id], tag)
		}
	}
	type image struct {
		id      string
		created time.Time
	}
	var others []image
	for id := range tags {
		if protected[id] {
			continue
		}
		created, err := docker(ctx, "image", "inspect", "--format", "{{.Created}}", id)
		if err != nil {
			report.Warnings = append(report.Warnings, "image "+id+": "+err.Error())
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(created)))
		if err != nil {
			report.Warnings = append(report.Warnings, "image "+id+": unreadable creation time")
			continue
		}
		others = append(others, image{id, at})
	}
	sort.Slice(others, func(i, j int) bool { return others[i].created.After(others[j].created) })
	var removed []string
	for index, candidate := range others {
		if len(protected)+index < keep {
			continue
		}
		for _, tag := range tags[candidate.id] {
			reference := repository + ":" + tag
			if _, err := docker(ctx, "rmi", reference); err != nil {
				report.Warnings = append(report.Warnings, fmt.Sprintf("image %s: %v", reference, err))
				continue
			}
			removed = append(removed, reference)
		}
	}
	return removed
}

// activeImageReference is the image a runtime switch selected (launcher/image-reference) or, before any switch, the
// image of deployment.json, brique-local/<alias>@<runtime.image_digest>, which the installation built and Update reads.
func activeImageReference(store string, manifest deployment.Manifest) (string, error) {
	if _, err := os.Lstat(filepath.Join(store, installedImageFile)); !errors.Is(err, os.ErrNotExist) {
		return readImageReference(store, installedImageFile)
	}
	reference := "brique-local/" + manifest.Alias + "@" + manifest.Runtime.ImageDigest
	if !localImageReference.MatchString(reference) {
		return "", errors.New("the deployment names no local image")
	}
	return reference, nil
}

func readImageReference(store, name string) (string, error) {
	raw, err := protectedfile.ReadProtectedFile(store, name, protectedfile.ProtectedFileOptions{MaxBytes: 4096})
	if err != nil {
		return "", err
	}
	reference := strings.TrimSpace(string(raw))
	if !localImageReference.MatchString(reference) {
		return "", errors.New("unexpected image reference")
	}
	return reference, nil
}
