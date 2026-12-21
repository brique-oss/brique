/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// restoredAdministration is what a restore installs beside the restored state: the ./admin, the deploy/ recipes and
// the host/brique-launcher of the deployment that restores it. The restored directory is then administered on its
// own, like an installed deployment (its ./admin takes its own directory by default). Without them it could only be
// driven by the ./admin of another deployment through BRIQUE_DEPLOY_DIR, and not at all once that one is gone.
var restoredAdministration = []string{"admin", "deploy", "host/brique-launcher"}

// administrationFileLimit bounds one copied file: the host launcher is the largest.
const administrationFileLimit = 512 << 20

func installRestoredAdministration(source, staged string) error {
	if !filepath.IsAbs(source) || filepath.Clean(source) != source {
		return errors.New("the administration directory must be a canonical absolute path")
	}
	for _, name := range restoredAdministration {
		if err := copyAdministrationEntry(filepath.Join(source, name), filepath.Join(staged, name)); err != nil {
			return fmt.Errorf("administration %s: %w", name, err)
		}
	}
	return nil
}

// copyAdministrationEntry copies a regular file or a directory of them, keeping the owner's permission bits and
// refusing links and special files. It never replaces what the restored state already holds.
func copyAdministrationEntry(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil {
		return err
	}
	switch {
	case info.IsDir():
		if err := os.Mkdir(to, 0o700); err != nil {
			return err
		}
		entries, err := os.ReadDir(from)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := copyAdministrationEntry(filepath.Join(from, entry.Name()), filepath.Join(to, entry.Name())); err != nil {
				return err
			}
		}
		return nil
	case info.Mode().IsRegular():
		if info.Size() > administrationFileLimit {
			return fmt.Errorf("%s is larger than expected", filepath.Base(from))
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return err
		}
		input, err := os.Open(from)
		if err != nil {
			return err
		}
		defer input.Close()
		if opened, err := input.Stat(); err != nil || !os.SameFile(info, opened) {
			return errors.New("file changed while opening")
		}
		output, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm()&0o700)
		if err != nil {
			return err
		}
		if _, err := io.Copy(output, io.LimitReader(input, administrationFileLimit)); err != nil {
			output.Close()
			return err
		}
		if err := output.Sync(); err != nil {
			output.Close()
			return err
		}
		return output.Close()
	default:
		return fmt.Errorf("%s is not a regular file or directory", filepath.Base(from))
	}
}
