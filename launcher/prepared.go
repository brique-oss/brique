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
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"brique_engine/contracts/deployment"
	"brique_engine/platform/protectedfile"
)

type PreparedProfile struct {
	Manifest         deployment.Manifest `json:"manifest"`
	WrapperManifest  string              `json:"wrapper_manifest"`
	PublicationStore string              `json:"publication_store,omitempty"`
}

// BootstrapPrepared registers the contents of a prepared deployment once.
// Subsequent boots verify the same selection and preserve the operator's state.
func (s Store) BootstrapPrepared(ctx context.Context, profile PreparedProfile, options AddOptions) (Instance, error) {
	if err := profile.Manifest.Validate(); err != nil {
		return Instance{}, err
	}
	options.Alias = profile.Manifest.Alias
	options.Autostart = true
	transition, err := ReadRuntimeTransition(s.Directory)
	if err != nil {
		return Instance{}, err
	}
	if transition != nil && !reflect.DeepEqual(profile.Manifest, transition.selection().Manifest) {
		return Instance{}, errors.New("deployment manifest differs from the staged runtime selection")
	}
	if profile.PublicationStore != "" {
		if profile.Manifest.Publication == nil {
			return Instance{}, errors.New("publication store requires a deployment publication")
		}
		generation := profile.Manifest.Publication.Generation
		registry, err := s.List()
		if err != nil {
			return Instance{}, err
		}
		if len(registry.Instances) == 1 {
			previous := registry.Instances[0]
			if previous.Prepared != nil && (transition != nil || reflect.DeepEqual(previous.Prepared, &profile)) {
				generation = previous.PublicationID
			}
		}
		options.PublicationPath = filepath.Join(profile.PublicationStore, generation)
	}
	instance, err := s.resolve(ctx, options)
	if err != nil {
		return Instance{}, err
	}
	instance.Prepared = &profile
	if transition != nil {
		if instance.RuntimeID != transition.selection().RuntimeID {
			return Instance{}, errors.New("runtime package differs from the staged runtime selection")
		}
		instance.Autostart = false
	}
	if !instance.validPrepared() {
		return Instance{}, errors.New("installed runtime, publication or mounts do not match the deployment")
	}
	if err := protectedfile.ValidateProtectedDirectory(instance.SecurityDirectory, nil); err != nil {
		return Instance{}, err
	}
	err = s.withLock(func(registry *Registry) error {
		if len(registry.Instances) == 0 {
			if transition != nil {
				return errors.New("staged runtime is missing the previous launcher registry")
			}
			// Restored directories and staged runtime switches start in maintenance.
			marker := filepath.Join(s.Directory, firstStartStoppedFile)
			if _, err := os.Lstat(marker); !errors.Is(err, os.ErrNotExist) {
				raw, err := protectedfile.ReadProtectedFile(s.Directory, firstStartStoppedFile, protectedfile.ProtectedFileOptions{MaxBytes: 64})
				if err != nil || string(raw) != "stopped\n" {
					return errors.New("invalid first start state")
				}
				instance.Autostart = false
			}
			registry.Instances = append(registry.Instances, instance)
			registry.Revision++
			return s.write(*registry)
		}
		if len(registry.Instances) == 1 {
			expected := instance
			expected.Autostart = registry.Instances[0].Autostart
			if reflect.DeepEqual(registry.Instances[0], expected) {
				instance = registry.Instances[0]
				return nil
			}
			if transition.replacePreparedRuntime(registry.Instances[0], instance) {
				registry.Instances[0] = instance
				registry.Revision++
				return s.write(*registry)
			}
		}
		return preparedDifference(registry.Instances[0], instance)
	})
	return instance, err
}

// preparedDifference is the refusal of a prepared deployment that no longer matches the registered one: it names
// the fields of deployment.json that changed, and for the signing key fingerprint both key IDs (public values).
func preparedDifference(registered, next Instance) error {
	var fields []string
	if registered.Prepared != nil && next.Prepared != nil {
		before, after := reflect.ValueOf(registered.Prepared.Manifest), reflect.ValueOf(next.Prepared.Manifest)
		for index := range before.NumField() {
			if !reflect.DeepEqual(before.Field(index).Interface(), after.Field(index).Interface()) {
				name, _, _ := strings.Cut(before.Type().Field(index).Tag.Get("json"), ",")
				fields = append(fields, name)
			}
		}
	}
	if slices.Contains(fields, "expected_public_key_fingerprint") {
		return fmt.Errorf("deployment.json expects signing key %s but the deployment was registered with %s; "+
			"expected_public_key_fingerprint must be the key ID of machine/keys/message-signer.pem",
			next.Prepared.Manifest.ExpectedPublicKeyFingerprint, registered.Prepared.Manifest.ExpectedPublicKeyFingerprint)
	}
	if len(fields) > 0 {
		return fmt.Errorf("existing launcher registry differs from the prepared deployment: deployment.json changed %s",
			strings.Join(fields, ", "))
	}
	return errors.New("existing launcher registry differs from the prepared deployment")
}

func (instance Instance) validPrepared() bool {
	if instance.Prepared == nil {
		return true
	}
	profile := instance.Prepared
	manifest := profile.Manifest
	if manifest.Validate() != nil || manifest.Alias != instance.Alias ||
		!filepath.IsAbs(profile.WrapperManifest) || filepath.Clean(profile.WrapperManifest) != profile.WrapperManifest ||
		instance.RuntimePath == "" || instance.SecurityObject == nil || instance.RootObject == *instance.SecurityObject ||
		instance.Supervision != SupervisionManaged || instance.Build.OS+"/"+instance.Build.Arch != manifest.Runtime.Platform ||
		instance.Build.VCSRevision != manifest.Runtime.Commit {
		return false
	}
	if manifest.Publication == nil {
		return instance.PublicationPath == "" && profile.PublicationStore == ""
	}
	if profile.PublicationStore != "" {
		return filepath.IsAbs(profile.PublicationStore) && filepath.Clean(profile.PublicationStore) == profile.PublicationStore &&
			publicationIDPattern.MatchString(instance.PublicationID) &&
			instance.PublicationPath == filepath.Join(profile.PublicationStore, instance.PublicationID)
	}
	return instance.PublicationID == manifest.Publication.Generation
}

func (s Store) savePreparedPublication(previous, next Instance) error {
	return s.withLock(func(registry *Registry) error {
		if len(registry.Instances) != 1 || !reflect.DeepEqual(registry.Instances[0], previous) || !next.validPrepared() {
			return errors.New("prepared deployment changed during publication")
		}
		registry.Instances[0] = next
		registry.Revision++
		return s.write(*registry)
	})
}

var errPreparedRegistry = errors.New("the prepared deployment owns this launcher registry")
