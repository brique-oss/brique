/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"brique_engine/contracts/deployment"
	"brique_engine/contracts/publication"
	"brique_engine/platform/filesystem"
	"brique_engine/platform/locking"
	"brique_engine/platform/protectedfile"
)

const (
	coldBackupFormat      = "brique.cold-backup/1"
	coldBackupManifest    = "backup.json"
	coldBackupArchive     = "state.tar"
	firstStartStoppedFile = "first-start-stopped"
)

type ColdCheckpoint = deployment.ColdCheckpoint

// DeploymentMaintenance connects host orchestration with Brique Sec's
// identity and cold-state verification at the command boundary.
type DeploymentMaintenance struct {
	ReadCheckpoint func(expected, root, machine string) (ColdCheckpoint, error)
	VerifyIdentity func(machine, expected string) error
}

type ColdBackup struct {
	Format        string         `json:"format"`
	CreatedAt     time.Time      `json:"created_at"`
	ArchiveDigest string         `json:"archive_digest"`
	RuntimeID     string         `json:"runtime_id"`
	PublicationID string         `json:"publication_id,omitempty"`
	Checkpoint    ColdCheckpoint `json:"checkpoint"`
}

func ReadDeploymentFile(file string) (deployment.Manifest, error) {
	raw, err := readColdFile(file, deployment.ManifestLimit)
	if err != nil {
		return deployment.Manifest{}, err
	}
	return deployment.ReadManifest(strings.NewReader(string(raw)))
}

func deploymentOnHost(directory string) (deployment.Manifest, error) {
	actual, err := filepath.EvalSymlinks(directory)
	if err != nil || actual != directory || !filepath.IsAbs(directory) {
		return deployment.Manifest{}, errors.New("deployment directory must be an existing canonical absolute path")
	}
	manifest, err := ReadDeploymentFile(filepath.Join(directory, "deployment.json"))
	if err != nil {
		return deployment.Manifest{}, err
	}
	if manifest.Paths.Instance != filepath.Join(directory, "instance") ||
		manifest.Paths.Security != filepath.Join(directory, "machine") {
		return deployment.Manifest{}, errors.New("manifest paths do not match deployment directories")
	}
	return manifest, nil
}

func (maintenance DeploymentMaintenance) TakeColdCheckpoint(directory string) (ColdCheckpoint, error) {
	manifest, err := deploymentOnHost(directory)
	if err != nil {
		return ColdCheckpoint{}, err
	}
	root, machine := filepath.Join(manifest.Paths.Instance, "root"), manifest.Paths.Security
	unlock, err := lockColdState(root, machine)
	if err != nil {
		return ColdCheckpoint{}, err
	}
	defer unlock()
	return maintenance.ReadCheckpoint(manifest.ExpectedPublicKeyFingerprint, root, machine)
}

func (maintenance DeploymentMaintenance) CreateColdBackup(directory, backupDirectory, runtimeFile, selectedPublication string) (string, error) {
	manifest, err := deploymentOnHost(directory)
	if err != nil {
		return "", err
	}
	runtime, err := ReadDeploymentRuntime(runtimeFile, manifest.Runtime)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(backupDirectory) || filepath.Clean(backupDirectory) != backupDirectory {
		return "", errors.New("backup directory must be canonical and absolute")
	}
	for _, root := range []string{manifest.Paths.Instance, manifest.Paths.Security, manifest.Paths.Publication, filepath.Join(directory, "proxy")} {
		if root != "" && (backupDirectory == root || strings.HasPrefix(backupDirectory, root+string(os.PathSeparator))) {
			return "", errors.New("backup destination overlaps durable input")
		}
	}
	if err := protectedfile.CreateProtectedDirectory(backupDirectory); err != nil {
		return "", err
	}
	if err := protectedfile.ValidateProtectedDirectory(backupDirectory, nil); err != nil {
		return "", err
	}
	if actual, err := filepath.EvalSymlinks(backupDirectory); err != nil || actual != backupDirectory {
		return "", errors.New("backup directory must not traverse symlinks")
	}
	if err := checkPortableCheckout(manifest.Paths.Instance); err != nil {
		return "", err
	}
	root := filepath.Join(manifest.Paths.Instance, "root")
	unlock, err := lockColdState(root, manifest.Paths.Security)
	if err != nil {
		return "", err
	}
	defer unlock()
	checkpoint, err := maintenance.ReadCheckpoint(manifest.ExpectedPublicKeyFingerprint, root, manifest.Paths.Security)
	if err != nil {
		return "", err
	}
	selectedPublication, err = verifyBackupPublication(manifest.Paths.Publication, manifest.Publication, selectedPublication)
	if err != nil {
		return "", err
	}

	now := time.Now().UTC()
	prefix := now.Format("20060102T150405Z") + "-"
	staged, err := os.MkdirTemp(backupDirectory, ".creating-"+prefix)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(staged)
	target := filepath.Join(backupDirectory, strings.TrimPrefix(filepath.Base(staged), ".creating-"))
	archive, err := os.OpenFile(filepath.Join(staged, coldBackupArchive), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	digest := sha256.New()
	writer := tar.NewWriter(io.MultiWriter(archive, digest))
	inputs := []struct{ name, source string }{
		{"deployment.json", filepath.Join(directory, "deployment.json")},
		{RuntimeManifestName, runtimeFile},
		{"instance", manifest.Paths.Instance},
		{"machine", manifest.Paths.Security},
	}
	if manifest.Paths.Publication != "" {
		inputs = append(inputs, struct{ name, source string }{"publication", manifest.Paths.Publication})
	}
	if manifest.Web != nil && manifest.Web.Profile != "local" {
		inputs = append(inputs, struct{ name, source string }{"proxy", filepath.Join(directory, "proxy")})
	}
	for _, input := range inputs {
		if err := archiveTree(writer, input.name, input.source); err != nil {
			_ = archive.Close()
			return "", err
		}
	}
	if err := errors.Join(writer.Close(), archive.Sync(), archive.Close()); err != nil {
		return "", err
	}
	record := ColdBackup{Format: coldBackupFormat, CreatedAt: now, ArchiveDigest: digestString(digest.Sum(nil)),
		RuntimeID: runtime.RuntimeID, PublicationID: selectedPublication, Checkpoint: checkpoint}
	raw, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return "", err
	}
	if err := protectedfile.WriteProtectedFile(staged, coldBackupManifest, append(raw, '\n'), 0o600); err != nil {
		return "", err
	}
	if err := os.Rename(staged, target); err != nil {
		return "", err
	}
	filesystem.SyncDir(backupDirectory)
	return target, nil
}

// RestoreColdBackup restores a cold backup into target, a new directory, and installs there the administration of
// the deployment that restores it (administration: the directory of its ./admin, deploy/ and host/brique-launcher).
func (maintenance DeploymentMaintenance) RestoreColdBackup(backupDirectory, target, runtimeFile, imageReference, checkpointFile, administration string) error {
	if err := protectedfile.ValidateProtectedDirectory(backupDirectory, nil); err != nil {
		return err
	}
	var record ColdBackup
	if err := readColdJSON(filepath.Join(backupDirectory, coldBackupManifest), &record); err != nil {
		return err
	}
	if record.Format != coldBackupFormat || record.CreatedAt.IsZero() || !runtimeIDPattern.MatchString(record.RuntimeID) ||
		!validColdCheckpoint(record.Checkpoint) || !coldDigestValid(record.ArchiveDigest) {
		return errors.New("invalid cold backup record")
	}
	var authoritative ColdCheckpoint
	if err := readColdJSON(checkpointFile, &authoritative); err != nil {
		return err
	}
	if record.Checkpoint != authoritative {
		return errors.New("backup differs from the stopped source activation or replay checkpoint; restore remains closed")
	}
	parent := filepath.Dir(target)
	actualParent, err := filepath.EvalSymlinks(parent)
	if err != nil || !filepath.IsAbs(target) || filepath.Clean(target) != target || actualParent != parent {
		return errors.New("restore destination must be a new absolute directory under a canonical parent")
	}
	lock, err := locking.AcquireDirectoryLock(parent)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := requiresAbsent(target); err != nil {
		return err
	}
	staged, err := os.MkdirTemp(parent, ".brique-restore-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)
	if err := readColdArchive(backupDirectory, staged, record.ArchiveDigest); err != nil {
		return err
	}
	manifest, err := ReadDeploymentFile(filepath.Join(staged, "deployment.json"))
	if err != nil {
		return err
	}
	digest, err := deployment.ImageReferenceDigest(imageReference)
	if err != nil || digest != manifest.Runtime.ImageDigest {
		return errors.New("installed image digest differs from the backup")
	}
	if _, err := readColdFile(filepath.Join(staged, "instance", "root", "context.json"), 4<<20); err != nil {
		return err
	}
	savedRuntime, err := ReadDeploymentRuntime(filepath.Join(staged, RuntimeManifestName), manifest.Runtime)
	if err != nil || savedRuntime.RuntimeID != record.RuntimeID {
		return errors.New("archived runtime manifest differs from the backup")
	}
	installedRuntime, err := ReadDeploymentRuntime(runtimeFile, manifest.Runtime)
	if err != nil || installedRuntime.RuntimeID != record.RuntimeID {
		return errors.New("installed runtime differs from the backup")
	}
	actual, err := maintenance.ReadCheckpoint(manifest.ExpectedPublicKeyFingerprint, filepath.Join(staged, "instance", "root"), filepath.Join(staged, "machine"))
	if err != nil {
		return err
	}
	if actual != authoritative {
		return errors.New("restored activation, identity or replay does not match the checkpoint")
	}
	manifest.Paths.Instance = filepath.Join(target, "instance")
	manifest.Paths.Security = filepath.Join(target, "machine")
	if manifest.Publication != nil {
		if _, err := verifyBackupPublication(filepath.Join(staged, "publication"), manifest.Publication, record.PublicationID); err != nil {
			return err
		}
		manifest.Paths.Publication = filepath.Join(target, "publication")
		manifest.Publication.Generation = record.PublicationID
	} else if record.PublicationID != "" {
		return errors.New("unexpected publication in the backup record")
	}
	if err := manifest.Validate(); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	if err := protectedfile.WriteProtectedFile(staged, "deployment.json", append(raw, '\n'), 0o600); err != nil {
		return err
	}
	if err := protectedfile.WriteProtectedFile(staged, "launcher/"+firstStartStoppedFile, []byte("stopped\n"), 0o600); err != nil {
		return err
	}
	if err := installRestoredAdministration(administration, staged); err != nil {
		return err
	}
	if err := requiresAbsent(target); err != nil {
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		return err
	}
	filesystem.SyncDir(parent)
	return nil
}

func readColdArchive(backupDirectory, staged, expected string) error {
	file, err := protectedfile.OpenProtectedFile(filepath.Join(backupDirectory, coldBackupArchive), false, nil, nil)
	if err != nil {
		return err
	}
	defer file.Close()
	digest := sha256.New()
	reader := io.TeeReader(file, digest)
	if staged != "" {
		if err := extractColdArchive(reader, staged); err != nil {
			return err
		}
	}
	if _, err := io.Copy(io.Discard, reader); err != nil {
		return err
	}
	if digestString(digest.Sum(nil)) != expected {
		return errors.New("backup archive digest mismatch")
	}
	return nil
}

func verifyBackupPublication(directory string, selected *deployment.Publication, generation string) (string, error) {
	if selected == nil {
		if directory != "" || generation != "" {
			return "", errors.New("unexpected backup publication")
		}
		return "", nil
	}
	if generation == "" {
		generation = selected.Generation
	}
	if _, err := inspectDeploymentPublication(directory, generation); err != nil {
		return "", err
	}
	return generation, nil
}

func inspectDeploymentPublication(directory, generation string) (publication.Inspection, error) {
	if !publicationIDPattern.MatchString(generation) {
		return publication.Inspection{}, errors.New("invalid effective publication generation")
	}
	if _, err := os.Lstat(filepath.Join(directory, publication.ManifestName)); errors.Is(err, os.ErrNotExist) {
		directory = filepath.Join(directory, generation)
	}
	inspected, err := publication.Inspect(directory)
	if err != nil || inspected.Directory != directory || inspected.PublicationID != generation {
		return publication.Inspection{}, errors.New("effective publication is unavailable or invalid")
	}
	return inspected, nil
}

func lockColdState(root, machine string) (func(), error) {
	for _, directory := range []string{root, machine} {
		actual, err := filepath.EvalSymlinks(directory)
		if err != nil || actual != directory {
			return nil, errors.New("cold state directories must be available and canonical")
		}
	}
	rootLock, err := locking.AcquireDirectoryLock(root)
	if err != nil {
		return nil, fmt.Errorf("instance root is not stopped: %w", err)
	}
	machineLock, err := locking.AcquireDirectoryLock(machine)
	if err != nil {
		_ = rootLock.Close()
		return nil, fmt.Errorf("security directory is not stopped: %w", err)
	}
	return func() { _ = machineLock.Close(); _ = rootLock.Close() }, nil
}

func digestString(digest []byte) string { return "sha256:" + hex.EncodeToString(digest) }

func coldDigestValid(value string) bool {
	raw := strings.TrimPrefix(value, "sha256:")
	decoded, err := hex.DecodeString(raw)
	return value == digestString(decoded) && err == nil && len(decoded) == sha256.Size
}

func validColdCheckpoint(value ColdCheckpoint) bool {
	return value.Format == deployment.ColdCheckpointFormat && strings.HasPrefix(value.SigningKeyID, "bk1_") &&
		value.ActiveGeneration != "" && coldDigestValid(value.ActivationDigest) && coldDigestValid(value.ReplayDigest) &&
		(value.RequestedDigest == "" || coldDigestValid(value.RequestedDigest))
}

func checkPortableCheckout(instance string) error {
	gitPath := filepath.Join(instance, ".git")
	info, err := os.Lstat(gitPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.IsDir() {
		return errors.New("the checkout uses an external Git directory")
	}
	if _, err := os.Lstat(filepath.Join(gitPath, "objects", "info", "alternates")); !errors.Is(err, os.ErrNotExist) {
		return errors.New("the checkout uses external Git objects")
	}
	return nil
}

func readColdJSON(file string, destination any) error {
	raw, err := readColdFile(file, 64<<10)
	if err != nil {
		return err
	}
	return deployment.DecodeDocument(bytes.NewReader(raw), 64<<10, destination)
}
func readColdFile(file string, limit int64) ([]byte, error) {
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is unavailable or not a regular file", filepath.Base(file))
	}
	input, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	opened, err := input.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, errors.New("file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errors.New("file is unreadable or larger than expected")
	}
	return data, nil
}

func requiresAbsent(target string) error {
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return errors.New("restore requires a destination that does not exist")
	}
	return nil
}
