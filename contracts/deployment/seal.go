/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deployment

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
)

// Seal assembles the manifest for already prepared Linux artifacts. The plan
// has the WrapperManifest shape without files or definition_digest fields.
// The caller supplies the source definitions from the selected instance.
func Seal(plan io.Reader, artifactRoot string, definition func(context, wrapper string) (map[string]any, error)) ([]byte, error) {
	var manifest WrapperManifest
	if _, err := decode(plan, WrapperLimit, &manifest); err != nil {
		return nil, fmt.Errorf("wrapper preparation plan: %w", err)
	}
	if manifest.Format != WrapperFormat || manifest.Version != Version || !supportedPlatform(manifest.Platform) ||
		manifest.Files != nil || manifest.Wrappers == nil || len(manifest.Wrappers) > 1024 {
		return nil, errors.New("invalid wrapper preparation plan")
	}
	for i := range manifest.Wrappers {
		entry := &manifest.Wrappers[i]
		if !contextPath(entry.Context) || !elementName(entry.Name) || entry.DefinitionDigest != "" {
			return nil, fmt.Errorf("invalid wrapper preparation entry %d", i)
		}
		raw, err := definition(entry.Context, entry.Name)
		if err != nil {
			return nil, err
		}
		if raw["mode"] != entry.Mode {
			return nil, fmt.Errorf("wrapper %s/%s: planned mode differs from the Context", entry.Context, entry.Name)
		}
		entry.DefinitionDigest, err = DefinitionDigest(raw)
		if err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(artifactRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files := []File{}
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || entry.IsDir() {
			return walkErr
		}
		if !relativePath(name) || len(files) >= 32768 {
			return errors.New("prepared wrapper files exceed inventory bounds")
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("prepared wrapper bundle requires regular files: %s", name)
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		hash := sha256.New()
		size, err := io.Copy(hash, file)
		closeErr := file.Close()
		if err != nil || closeErr != nil || size != info.Size() {
			return fmt.Errorf("cannot inventory prepared wrapper file: %s", name)
		}
		files = append(files, File{Path: name, Size: size, Digest: "sha256:" + hex.EncodeToString(hash.Sum(nil))})
		return nil
	})
	if err != nil {
		return nil, err
	}
	// WalkDir orders entries per directory, not by the full bytewise file path.
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	manifest.Files = files
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if len(raw) > WrapperLimit {
		return nil, errors.New("prepared wrapper manifest exceeds size limit")
	}
	return raw, nil
}
