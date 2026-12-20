/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"brique_engine/contracts/deployment"
	"brique_engine/platform/filesystem"
	"brique_engine/platform/protectedfile"
)

const (
	runtimeTransitionFile   = "runtime-transition.json"
	installedImageFile      = "image-reference"
	runtimeTransitionFormat = "brique.runtime-transition/1"
)

type RuntimeSelection struct {
	Manifest  deployment.Manifest `json:"manifest"`
	Image     string              `json:"image"`
	RuntimeID string              `json:"runtime_id"`
}

type RuntimeTransition struct {
	Format     string           `json:"format"`
	Previous   RuntimeSelection `json:"previous"`
	Candidate  RuntimeSelection `json:"candidate"`
	Selected   string           `json:"selected"`
	Backup     string           `json:"backup"`
	WasRunning bool             `json:"was_running"`
}

func CheckRuntimeTransition(directory, candidateFile, previousImage, candidateImage, previousRuntimeFile, candidateRuntimeFile string) (RuntimeTransition, error) {
	previous, err := deploymentOnHost(directory)
	if err != nil {
		return RuntimeTransition{}, err
	}
	candidate, err := ReadDeploymentFile(candidateFile)
	if err != nil {
		return RuntimeTransition{}, err
	}
	if err := compatibleDeployments(previous, candidate); err != nil {
		return RuntimeTransition{}, err
	}
	oldRuntime, err := ReadDeploymentRuntime(previousRuntimeFile, previous.Runtime)
	if err != nil {
		return RuntimeTransition{}, fmt.Errorf("installed runtime: %w", err)
	}
	newRuntime, err := ReadDeploymentRuntime(candidateRuntimeFile, candidate.Runtime)
	if err != nil {
		return RuntimeTransition{}, fmt.Errorf("candidate runtime: %w", err)
	}
	transition := RuntimeTransition{Format: runtimeTransitionFormat, Selected: "candidate",
		Previous:  RuntimeSelection{previous, previousImage, oldRuntime.RuntimeID},
		Candidate: RuntimeSelection{candidate, candidateImage, newRuntime.RuntimeID}}
	if err := transition.validate(); err != nil {
		return RuntimeTransition{}, err
	}
	return transition, nil
}

func compatibleDeployments(previous, candidate deployment.Manifest) error {
	if previous.Runtime.ImageDigest == candidate.Runtime.ImageDigest ||
		previous.Runtime.Platform != candidate.Runtime.Platform ||
		previous.Runtime.WrapperManifestDigest != candidate.Runtime.WrapperManifestDigest {
		return errors.New("runtime transition requires a different image on the same platform with the same prepared Wrapper inventory")
	}
	previous.Runtime = candidate.Runtime
	if !reflect.DeepEqual(previous, candidate) {
		return errors.New("runtime transition cannot change the deployment identity, mounts or configuration")
	}
	return nil
}

func (transition RuntimeTransition) selection() RuntimeSelection {
	if transition.Selected == "previous" {
		return transition.Previous
	}
	return transition.Candidate
}

func (transition RuntimeTransition) validate() error {
	if transition.Format != runtimeTransitionFormat ||
		(transition.Selected != "candidate" && transition.Selected != "previous") {
		return errors.New("invalid runtime transition record")
	}
	for _, selection := range []RuntimeSelection{transition.Previous, transition.Candidate} {
		digest, err := deployment.ImageReferenceDigest(selection.Image)
		if err != nil || digest != selection.Manifest.Runtime.ImageDigest ||
			selection.Manifest.Validate() != nil || !runtimeIDPattern.MatchString(selection.RuntimeID) {
			return errors.New("runtime transition selection is invalid")
		}
	}
	return compatibleDeployments(transition.Previous.Manifest, transition.Candidate.Manifest)
}

func ReadRuntimeTransition(store string) (*RuntimeTransition, error) {
	if _, err := os.Lstat(filepath.Join(store, runtimeTransitionFile)); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	raw, err := protectedfile.ReadProtectedFile(store, runtimeTransitionFile, protectedfile.ProtectedFileOptions{MaxBytes: 128 << 10})
	if err != nil {
		return nil, err
	}
	var result RuntimeTransition
	if err := deployment.DecodeDocument(bytes.NewReader(raw), 128<<10, &result); err != nil {
		return nil, err
	}
	if err := result.validate(); err != nil || !filepath.IsAbs(result.Backup) {
		return nil, errors.New("invalid durable runtime transition")
	}
	return &result, nil
}

func (maintenance DeploymentMaintenance) StageRuntimeTransition(directory, backup string, wasRunning bool, transition RuntimeTransition) error {
	if err := transition.validate(); err != nil {
		return err
	}
	store := filepath.Join(directory, "launcher")
	if !filepath.IsAbs(backup) {
		return errors.New("runtime transition requires an absolute backup directory")
	}
	unlock, err := lockTransitionState(store, transition.Previous.Manifest)
	if err != nil {
		return err
	}
	defer unlock()
	if existing, err := ReadRuntimeTransition(store); err != nil || existing != nil {
		return errors.New("another runtime transition needs recovery")
	}
	old, err := deploymentOnHost(directory)
	if err != nil || !reflect.DeepEqual(old, transition.Previous.Manifest) {
		return errors.New("deployment changed during runtime transition")
	}
	registry, err := (Store{Directory: store}).List()
	if err != nil || len(registry.Instances) != 1 || registry.Instances[0].Prepared == nil ||
		registry.Instances[0].RuntimeID != transition.Previous.RuntimeID || registry.Instances[0].Autostart {
		return errors.New("transition requires the previous launcher registry with its instance explicitly stopped")
	}
	var record ColdBackup
	if err := readColdJSON(filepath.Join(backup, coldBackupManifest), &record); err != nil {
		return err
	}
	actual, err := maintenance.ReadCheckpoint(old.ExpectedPublicKeyFingerprint, filepath.Join(old.Paths.Instance, "root"), old.Paths.Security)
	if err != nil || record.Format != coldBackupFormat || record.RuntimeID != transition.Previous.RuntimeID ||
		record.Checkpoint != actual || !coldDigestValid(record.ArchiveDigest) {
		return errors.New("transition requires a backup of the current cold durable state")
	}
	if err := readColdArchive(backup, "", record.ArchiveDigest); err != nil {
		return fmt.Errorf("transition backup could not be verified: %w", err)
	}
	transition.Backup, transition.WasRunning = backup, wasRunning
	return materializeRuntimeSelection(directory, store, transition)
}

func SelectPreviousRuntime(directory string) (*RuntimeTransition, error) {
	store := filepath.Join(directory, "launcher")
	transition, err := ReadRuntimeTransition(store)
	if err != nil || transition == nil {
		return nil, errors.New("no recoverable runtime transition")
	}
	unlock, err := lockTransitionState(store, transition.Previous.Manifest)
	if err != nil {
		return nil, err
	}
	defer unlock()
	transition.Selected = "previous"
	if err := materializeRuntimeSelection(directory, store, *transition); err != nil {
		return nil, err
	}
	return transition, nil
}

// Persist the intent before replacing either host input. Bootstrap refuses the
// other image while the transition is pending, including after interrupted writes.
func materializeRuntimeSelection(directory, store string, transition RuntimeTransition) error {
	raw, err := json.MarshalIndent(transition, "", "  ")
	if err != nil {
		return err
	}
	if err := protectedfile.WriteProtectedFile(store, runtimeTransitionFile, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	selection := transition.selection()
	manifest, err := json.MarshalIndent(selection.Manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := filesystem.WriteFileAtomic(filepath.Join(directory, "deployment.json"), append(manifest, '\n'), 0o600); err != nil {
		return err
	}
	return protectedfile.WriteProtectedFile(store, installedImageFile, []byte(selection.Image+"\n"), 0o600)
}

func CompleteRuntimeTransition(directory string) error {
	store := filepath.Join(directory, "launcher")
	transition, err := ReadRuntimeTransition(store)
	if err != nil || transition == nil {
		return errors.New("no runtime transition to complete")
	}
	selected := transition.selection()
	manifest, err := deploymentOnHost(directory)
	if err != nil || !reflect.DeepEqual(manifest, selected.Manifest) {
		return errors.New("deployment manifest does not confirm the runtime selection")
	}
	pinned, err := protectedfile.ReadProtectedFile(store, installedImageFile, protectedfile.ProtectedFileOptions{MaxBytes: 4096})
	if err != nil || string(pinned) != selected.Image+"\n" {
		return errors.New("installed image reference does not confirm the runtime selection")
	}
	installed, err := (Store{Directory: store}).Get(selected.Manifest.Alias)
	if err != nil || installed.Prepared == nil || installed.RuntimeID != selected.RuntimeID ||
		!reflect.DeepEqual(installed.Prepared.Manifest, selected.Manifest) {
		return errors.New("selected runtime has not been installed by the launcher")
	}
	if err := rememberPreviousImage(store, *transition); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(store, runtimeTransitionFile)); err != nil {
		return err
	}
	filesystem.SyncDir(store)
	return nil
}

// rememberPreviousImage records the image a completed switch left: retention keeps it for a return. A return to
// the previous image keeps the record of the one before.
func rememberPreviousImage(store string, transition RuntimeTransition) error {
	if transition.Selected != "candidate" || transition.Previous.Image == "" {
		return nil
	}
	return protectedfile.WriteProtectedFile(store, previousImageFile, []byte(transition.Previous.Image+"\n"), 0o600)
}

func lockTransitionState(store string, manifest deployment.Manifest) (func(), error) {
	unlockState, err := lockColdState(filepath.Join(manifest.Paths.Instance, "root"), manifest.Paths.Security)
	if err != nil {
		return nil, err
	}
	registry := filepath.Join(store, "registry")
	if err := protectedfile.ValidateProtectedDirectory(registry, nil); err != nil {
		unlockState()
		return nil, err
	}
	file, err := protectedfile.OpenProtectedFile(filepath.Join(registry, "supervisor.lock"), true, nil, nil)
	if err != nil {
		unlockState()
		return nil, err
	}
	locked, err := protectedfile.LockFile(file, false)
	if err != nil || !locked {
		_ = file.Close()
		unlockState()
		return nil, errors.New("runtime transition requires the launcher service to be stopped")
	}
	return func() {
		_ = protectedfile.UnlockFile(file)
		_ = file.Close()
		unlockState()
	}, nil
}

func MarkPreparedStopped(directory string) error {
	manifest, err := deploymentOnHost(directory)
	if err != nil {
		return err
	}
	store := Store{Directory: filepath.Join(directory, "launcher")}
	unlock, err := lockTransitionState(store.Directory, manifest)
	if err != nil {
		return err
	}
	defer unlock()
	_, err = store.setAutostart(manifest.Alias, false, true)
	return err
}

func (transition *RuntimeTransition) replacePreparedRuntime(current, next Instance) bool {
	if transition == nil || current.Prepared == nil || next.Prepared == nil {
		return false
	}
	other := transition.Previous
	if transition.Selected == "previous" {
		other = transition.Candidate
	}
	selected := transition.selection()
	if !reflect.DeepEqual(current.Prepared.Manifest, other.Manifest) || current.RuntimeID != other.RuntimeID ||
		!reflect.DeepEqual(next.Prepared.Manifest, selected.Manifest) || next.RuntimeID != selected.RuntimeID {
		return false
	}
	current.Prepared, current.RuntimeID, current.Build = next.Prepared, next.RuntimeID, next.Build
	current.Autostart = next.Autostart
	return reflect.DeepEqual(current, next)
}
