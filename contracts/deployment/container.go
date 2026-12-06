/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deployment

import (
	"errors"
	"path"
	"strings"
)

const (
	ContainerManifest  = "/etc/brique/deployment.json"
	ContainerRoot      = "/var/lib/brique/instance/root"
	ContainerMachine   = "/var/lib/brique/machine"
	ContainerDiscovery = "/run/brique/engine"
)

func ImageReferenceDigest(image string) (string, error) {
	repository, digest, found := strings.Cut(image, "@")
	if !found || repository == "" || !digestPattern.MatchString(digest) {
		return "", errors.New("installed image reference must use a SHA-256 digest")
	}
	return digest, nil
}

func (manifest Manifest) ValidateContainerSelection(platform, image, directory string) error {
	digest, err := ImageReferenceDigest(image)
	if err != nil || digest != manifest.Runtime.ImageDigest {
		return errors.New("installed image reference must match the deployment digest")
	}
	if platform != manifest.Runtime.Platform {
		return errors.New("image platform differs from the deployment")
	}
	if !absolutePath(directory) || manifest.Paths.Instance != path.Join(directory, "instance") ||
		manifest.Paths.Security != path.Join(directory, "machine") {
		return errors.New("mount sources differ from the deployment paths")
	}
	return nil
}
