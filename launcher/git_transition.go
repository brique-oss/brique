/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"brique_engine/contracts/deployment"
	"brique_engine/contracts/publication"
	"brique_engine/platform/filesystem"
	"brique_engine/platform/protectedfile"
)

const gitTransitionFile = "git-transition.json"
const gitOutcomeFile = "outcome.json"

type GitTransition struct {
	Plan                  GitPlan `json:"plan"`
	Backup                string  `json:"backup"`
	WasRunning            bool    `json:"was_running"`
	PreviousPublicationID string  `json:"previous_publication_id,omitempty"`
	NextPublicationID     string  `json:"next_publication_id,omitempty"`
}

type gitOutcome struct {
	Plan  GitPlan `json:"plan"`
	Phase string  `json:"phase"`
}

func (maintenance DeploymentMaintenance) CheckGitDeployment(directory string) error {
	manifest, err := deploymentOnHost(directory)
	if err != nil {
		return err
	}
	if _, err := manifest.Git.Transport(); err != nil {
		return err
	}
	return maintenance.VerifyIdentity(manifest.Paths.Security, manifest.ExpectedPublicKeyFingerprint)
}

func CheckGitPublication(directory, previous, next string) error {
	manifest, err := deploymentOnHost(directory)
	if err != nil {
		return err
	}
	plan, err := readGitPlan(filepath.Join(directory, "git-stage"))
	if err != nil || plan.Kind != "pull" {
		return errors.New("no prepared pull candidate")
	}
	root := filepath.Join(directory, "git-stage", "candidate", "root")
	if manifest.Publication == nil {
		if next != "" {
			return errors.New("Git UI activation requires a mounted publication store")
		}
		return nil
	}
	if previous == "" {
		previous = manifest.Publication.Generation
	}
	if next == "" {
		if plan.UIChanged {
			return errors.New("UI changes require a compatible prebuilt publication")
		}
		next = previous
	} else {
		if next == previous {
			return errors.New("Git UI activation requires a different prebuilt publication in the publication store")
		}
		if _, err := inspectDeploymentPublication(manifest.Paths.Publication, previous); err != nil {
			return err
		}
	}
	// Use the same notion of a publishable Context as the Launcher publisher.
	// The contents must be built and delivered upstream from the incoming revision.
	inspection, err := inspectDeploymentPublication(manifest.Paths.Publication, next)
	if err != nil {
		return err
	}
	return matchGitPublicationContexts(root, inspection.UIs)
}

func matchGitPublicationContexts(root string, uis []publication.UI) error {
	contexts, err := discoverUIContexts(root)
	if err != nil {
		return err
	}
	if len(contexts) != len(uis) {
		return errors.New("publication UI Contexts differ from the Git candidate")
	}
	for _, ui := range uis {
		if !contexts[ui.ContextPath] {
			return errors.New("publication UI Contexts differ from the Git candidate")
		}
		delete(contexts, ui.ContextPath)
	}
	return nil
}

func (maintenance DeploymentMaintenance) BeginGitTransition(directory, backup, previous, next string, wasRunning bool) error {
	if !filepath.IsAbs(backup) {
		return errors.New("Git apply requires an absolute backup directory")
	}
	if err := CheckGitPublication(directory, previous, next); err != nil {
		return err
	}
	manifest, err := deploymentOnHost(directory)
	if err != nil {
		return err
	}
	root, machine := filepath.Join(manifest.Paths.Instance, "root"), manifest.Paths.Security
	unlock, err := lockColdState(root, machine)
	if err != nil {
		return err
	}
	defer unlock()
	store := filepath.Join(directory, "launcher")
	if pending, err := ReadGitTransition(store); err != nil || pending != nil {
		return errors.New("another Git operation requires recovery")
	}
	if pending, err := ReadRuntimeTransition(store); err != nil || pending != nil {
		return errors.New("runtime transition requires recovery before Git apply")
	}
	stage := filepath.Join(directory, "git-stage")
	plan, err := readGitPlan(stage)
	if err != nil {
		return err
	}
	var snapshot ColdBackup
	if err := readColdJSON(filepath.Join(backup, coldBackupManifest), &snapshot); err != nil {
		return err
	}
	registry, err := (Store{Directory: store}).List()
	if err != nil || len(registry.Instances) != 1 || registry.Instances[0].Prepared == nil ||
		registry.Instances[0].Autostart || registry.Instances[0].RuntimeID != snapshot.RuntimeID ||
		registry.Instances[0].PublicationID != previous {
		return errors.New("Git apply requires the installed instance to be explicitly stopped")
	}
	checkpoint, err := maintenance.ReadCheckpoint(manifest.ExpectedPublicKeyFingerprint, root, machine)
	if err != nil || snapshot.Format != coldBackupFormat || checkpoint != snapshot.Checkpoint ||
		snapshot.PublicationID != previous || !coldDigestValid(snapshot.ArchiveDigest) {
		return errors.New("Git apply requires a checkpoint of the current cold deployment")
	}
	if err := readColdArchive(backup, "", snapshot.ArchiveDigest); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(stage, gitOutcomeFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	transition := GitTransition{plan, backup, wasRunning, previous, next}
	raw, err := json.Marshal(transition)
	if err != nil {
		return err
	}
	return protectedfile.WriteProtectedFile(store, gitTransitionFile, append(raw, '\n'), 0o600)
}

func ReadGitTransition(store string) (*GitTransition, error) {
	if _, err := os.Lstat(filepath.Join(store, gitTransitionFile)); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	raw, err := protectedfile.ReadProtectedFile(store, gitTransitionFile, protectedfile.ProtectedFileOptions{MaxBytes: 64 << 10})
	if err != nil {
		return nil, err
	}
	var transition GitTransition
	if err := deployment.DecodeDocument(bytes.NewReader(raw), 64<<10, &transition); err != nil || transition.Plan.Kind != "pull" ||
		!gitObjectID.MatchString(transition.Plan.Before) || !gitObjectID.MatchString(transition.Plan.After) ||
		transition.Plan.Before == transition.Plan.After ||
		!filepath.IsAbs(transition.Backup) {
		return nil, errors.New("invalid pending Git operation")
	}
	return &transition, nil
}

func GitRecoverySelection(directory string) (*GitTransition, error) {
	pending, err := ReadGitTransition(filepath.Join(directory, "launcher"))
	if err != nil || pending == nil {
		return nil, errors.New("no Git pull to recover")
	}
	plan, err := readGitPlan(filepath.Join(directory, "git-stage"))
	if err != nil || plan != pending.Plan {
		return nil, errors.New("original Git candidate is unavailable; leave the instance stopped and consult the backup")
	}
	return pending, nil
}

func CompleteGitTransition(directory, phase string) error {
	store := filepath.Join(directory, "launcher")
	pending, err := ReadGitTransition(store)
	if err != nil || pending == nil {
		return errors.New("no Git operation to complete")
	}
	var outcome gitOutcome
	if err := readColdJSON(filepath.Join(directory, "git-stage", gitOutcomeFile), &outcome); err != nil ||
		outcome.Plan != pending.Plan || outcome.Phase != phase || (phase != "applied" && phase != "recovered") {
		return errors.New("Git outcome has not been confirmed")
	}
	expected := pending.PreviousPublicationID
	if phase == "applied" && pending.NextPublicationID != "" {
		expected = pending.NextPublicationID
	}
	registry, err := (Store{Directory: store}).List()
	if err != nil || len(registry.Instances) != 1 || registry.Instances[0].PublicationID != expected ||
		registry.Instances[0].Autostart != pending.WasRunning {
		return errors.New("Git outcome has not restored the selected publication and operating state")
	}
	if err := os.Remove(filepath.Join(store, gitTransitionFile)); err != nil {
		return err
	}
	filesystem.SyncDir(store)
	return nil
}

func (role GitRole) recordGitOutcome(plan GitPlan, phase string) error {
	raw, err := json.Marshal(gitOutcome{plan, phase})
	if err != nil {
		return err
	}
	return protectedfile.WriteProtectedFile(role.stage, gitOutcomeFile, append(raw, '\n'), 0o600)
}
