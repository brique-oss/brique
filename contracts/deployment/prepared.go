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
	"path/filepath"
	"strings"
)

// DefinitionDigest binds one raw wrapper object from context.json. JSON
// whitespace and object member order do not affect it.
func DefinitionDigest(definition map[string]any) (string, error) {
	raw, err := json.Marshal(definition)
	if err != nil {
		return "", err
	}
	return Digest(raw), nil
}

// Prepared contains the execution inventory verified at boot. Its artifact tree
// must remain read-only for the lifetime of the engine.
type Prepared struct {
	root     string
	wrappers map[string]Wrapper
	contexts map[string]int
	bindings map[preparedBinding]struct{}
}

type preparedBinding struct {
	wrapper string
	binding Binding
}

// ReadPrepared checks the exact manifest bytes, target platform and disk
// inventory, including unexpected files. It does not execute any artifact.
func ReadPrepared(reader io.Reader, expectedDigest, platform, artifactRoot string) (*Prepared, error) {
	var manifest WrapperManifest
	raw, err := decode(reader, WrapperLimit, &manifest)
	if err != nil {
		return nil, fmt.Errorf("prepared wrapper manifest: %w", err)
	}
	if Digest(raw) != expectedDigest {
		return nil, errors.New("prepared wrapper manifest digest mismatch")
	}
	if manifest.Platform != platform {
		return nil, errors.New("prepared wrappers target a different platform")
	}
	if err := manifest.Validate(); err != nil {
		return nil, err
	}
	absolute, err := filepath.Abs(artifactRoot)
	if err != nil {
		return nil, errors.New("invalid prepared wrapper directory")
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.IsDir() {
		return nil, errors.New("prepared wrapper directory is unavailable or is a symlink")
	}
	root, err := os.OpenRoot(absolute)
	if err != nil {
		return nil, fmt.Errorf("open prepared wrapper directory: %w", err)
	}
	defer root.Close()
	if err := verifyFiles(root, manifest); err != nil {
		return nil, err
	}
	prepared := &Prepared{
		root: absolute, wrappers: make(map[string]Wrapper, len(manifest.Wrappers)),
		contexts: make(map[string]int), bindings: make(map[preparedBinding]struct{}),
	}
	for _, wrapper := range manifest.Wrappers {
		if _, exists := prepared.wrappers[wrapper.Name]; exists {
			return nil, fmt.Errorf("prepared wrapper name %s is used by more than one context", wrapper.Name)
		}
		prepared.wrappers[wrapper.Name] = wrapper
		prepared.contexts[wrapper.Context]++
		for _, binding := range wrapper.Bindings {
			prepared.bindings[preparedBinding{wrapper.Name, binding}] = struct{}{}
		}
	}
	return prepared, nil
}

func verifyFiles(root *os.Root, manifest WrapperManifest) error {
	expected := make(map[string]File, len(manifest.Files))
	executables := make(map[string]bool, len(manifest.Wrappers))
	for _, entry := range manifest.Files {
		expected[entry.Path] = entry
	}
	for _, wrapper := range manifest.Wrappers {
		executables[strings.TrimPrefix(wrapper.Command[0], WrapperImageRoot+"/")] = true
	}
	err := fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		file, ok := expected[name]
		if !ok {
			return fmt.Errorf("unexpected prepared wrapper file: %s", name)
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() != file.Size ||
			executables[name] && info.Mode().Perm()&0111 == 0 {
			return fmt.Errorf("invalid prepared wrapper file or mode: %s", name)
		}
		if err := verifyFileDigest(root, file); err != nil {
			return err
		}
		delete(expected, name)
		return nil
	})
	if err != nil {
		return err
	}
	// Report a missing file in inventory order to keep diagnostics stable.
	for _, file := range manifest.Files {
		if _, missing := expected[file.Path]; missing {
			return fmt.Errorf("missing prepared wrapper file: %s", file.Path)
		}
	}
	return nil
}

func verifyFileDigest(root *os.Root, file File) error {
	f, err := root.Open(filepath.FromSlash(file.Path))
	if err != nil {
		return err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f, file.Size))
	var extra [1]byte
	_, eof := f.Read(extra[:])
	if err != nil || eof != io.EOF || n != file.Size || file.Digest != "sha256:"+hex.EncodeToString(hash.Sum(nil)) {
		return fmt.Errorf("prepared wrapper file digest mismatch: %s", file.Path)
	}
	return nil
}

func (p *Prepared) ContextCount(context string) int { return p.contexts[context] }

func (p *Prepared) MissingOwner(scope string, seen map[string]bool) string {
	var first string
	for owner := range p.contexts {
		if containsPath(scope, owner) && !seen[owner] && (first == "" || owner < first) {
			first = owner
		}
	}
	return first
}

// Resolve returns a fresh command rewritten to use the verified artifact root.
func (p *Prepared) Resolve(context, name, mode, digest string) ([]string, error) {
	wrapper, ok := p.wrappers[name]
	if !ok || wrapper.Context != context || wrapper.Mode != mode || wrapper.DefinitionDigest != digest {
		return nil, fmt.Errorf("wrapper %s/%s differs from the prepared definition", context, name)
	}
	command := make([]string, len(wrapper.Command))
	copy(command, wrapper.Command)
	for i, arg := range command {
		if relative, ok := strings.CutPrefix(arg, WrapperImageRoot+"/"); ok {
			command[i] = filepath.Join(p.root, filepath.FromSlash(relative))
		}
	}
	return command, nil
}

func (p *Prepared) AllowsBinding(wrapper, kind, context, capacity string) bool {
	entry, ok := p.wrappers[wrapper]
	if !ok || entry.Mode != kind {
		return false
	}
	_, ok = p.bindings[preparedBinding{wrapper, Binding{Context: context, Capacity: capacity}}]
	return ok
}

// AllowsTransportBinding checks the owner-relative address used by the engine's
// wrapper relay. Capacities outside the owner use their full path after ":/".
func (p *Prepared) AllowsTransportBinding(wrapper, owner, address, capacity string) bool {
	entry, ok := p.wrappers[wrapper]
	if !ok || entry.Context != owner {
		return false
	}
	relative, ok := strings.CutPrefix(address, "@wrapper_"+wrapper+":/")
	if !ok {
		return false
	}
	target := owner
	if relative != "" {
		target += "/" + relative
	}
	if p.AllowsBinding(wrapper, entry.Mode, target, capacity) {
		return true
	}
	target = "/" + relative
	return !containsPath(owner, target) && p.AllowsBinding(wrapper, entry.Mode, target, capacity)
}
