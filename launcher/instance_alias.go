/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"brique_engine/platform/protectedfile"
)

// Rename updates the launcher alias while retaining the instance's identity.
func (s Store) Rename(alias, newAlias string) (Instance, error) {
	if !validAlias(newAlias) {
		return Instance{}, errors.New("invalid new instance alias")
	}
	return s.changeAlias(alias, newAlias)
}

func (s Store) changeAlias(alias, newAlias string) (Instance, error) {
	if !validAlias(alias) {
		return Instance{}, errors.New("invalid instance alias")
	}
	var result Instance
	err := s.withLock(func(registry *Registry) error {
		index := slices.IndexFunc(registry.Instances, func(instance Instance) bool { return instance.Alias == alias })
		if index < 0 {
			return fmt.Errorf("instance %q is not registered", alias)
		}
		result = registry.Instances[index]
		if result.Prepared != nil {
			return errPreparedRegistry
		}
		if alias == newAlias {
			return nil
		}
		if slices.ContainsFunc(registry.Instances, func(instance Instance) bool { return instance.Alias == newAlias }) {
			return fmt.Errorf("instance alias %q is already registered", newAlias)
		}
		updated := cloneRegistry(*registry)
		artifacts := aliasArtifacts{}
		if newAlias == "" {
			updated.Instances = slices.Delete(updated.Instances, index, index+1)
		} else {
			if err := artifacts.move(s.Directory, alias, newAlias); err != nil {
				return errors.Join(err, artifacts.undo())
			}
			result.Alias = newAlias
			result.PublicationPath = artifacts.publicationPath(result.PublicationPath)
			updated.Instances[index] = result
			slices.SortFunc(updated.Instances, func(a, b Instance) int { return strings.Compare(a.Alias, b.Alias) })
		}
		updated.Revision++
		committed := false
		err := s.withBrowserAssociations(func(directory string, current BrowserAssociations) (err error) {
			remotes, err := readRemoteDeployments(directory)
			if err != nil {
				return err
			}
			withoutRemotes, remotesChanged := remoteSources(remotes, alias, newAlias, "")
			withoutBrowser, browserChanged := browserAliases(current, alias, newAlias, "")
			withoutBrowser.Revision++
			var undo []func() error
			defer func() {
				if err == nil {
					return
				}
				for _, revert := range slices.Backward(undo) {
					if revertErr := revert(); revertErr != nil {
						err = errors.Join(err, fmt.Errorf("could not restore launcher references: %w", revertErr))
						break
					}
				}
			}()
			// Withdraw references before reassigning a name so an interruption
			// cannot leave a browser or deployment bound to an unrelated instance.
			if browserChanged {
				if err := writeBrowserAssociations(directory, withoutBrowser); err != nil {
					return err
				}
				undo = append(undo, func() error {
					current.Revision = withoutBrowser.Revision + 1
					return writeBrowserAssociations(directory, current)
				})
			}
			if remotesChanged {
				if err := writeRemoteDeployments(directory, withoutRemotes); err != nil {
					return err
				}
				undo = append(undo, func() error { return writeRemoteDeployments(directory, remotes) })
			}
			if err := s.write(updated); err != nil {
				return err
			}
			committed = true
			undo = append(undo, func() error {
				registry.Revision = updated.Revision + 1
				err := s.write(*registry)
				committed = err != nil
				return err
			})
			if newAlias == "" {
				return nil
			}
			if remotesChanged {
				renamed, _ := remoteSources(remotes, alias, newAlias, newAlias)
				if err := writeRemoteDeployments(directory, renamed); err != nil {
					return err
				}
				undo = append(undo, func() error { return writeRemoteDeployments(directory, withoutRemotes) })
			}
			if browserChanged {
				renamed, _ := browserAliases(current, alias, newAlias, newAlias)
				renamed.Revision = withoutBrowser.Revision + 1
				return writeBrowserAssociations(directory, renamed)
			}
			return nil
		})
		if err != nil && !committed {
			return errors.Join(err, artifacts.undo())
		}
		return err
	})
	return result, err
}

func remoteSources(remotes []remoteDeployment, alias, newAlias, replacement string) ([]remoteDeployment, bool) {
	next := slices.Clone(remotes)
	changed := false
	for index, entry := range next {
		switch {
		case entry.Source == alias:
			next[index].Source = replacement
		case newAlias != "" && entry.Source == newAlias:
			next[index].Source = ""
		default:
			continue
		}
		changed = true
	}
	return next, changed
}

func browserAliases(current BrowserAssociations, alias, newAlias, replacement string) (BrowserAssociations, bool) {
	next := current
	next.Entries = make([]BrowserAssociation, 0, len(current.Entries))
	changed := false
	for _, entry := range current.Entries {
		if !slices.Contains(entry.Instances, alias) && (newAlias == "" || !slices.Contains(entry.Instances, newAlias)) {
			next.Entries = append(next.Entries, entry)
			continue
		}
		changed = true
		if entry.Identity == newAlias || (entry.Identity == alias && replacement == "") {
			continue
		}
		if entry.Identity == alias {
			entry.Identity = replacement
		}
		instances := make([]string, 0, len(entry.Instances))
		for _, name := range entry.Instances {
			switch name {
			case alias:
				if replacement != "" {
					instances = append(instances, replacement)
				}
			case newAlias:
			default:
				instances = append(instances, name)
			}
		}
		slices.Sort(instances)
		entry.Instances = slices.Compact(instances)
		next.Entries = append(next.Entries, entry)
	}
	return next, changed
}

type aliasArtifacts struct {
	moves        [][2]string
	publications [][2]string
	restore      func() error
}

func (a *aliasArtifacts) move(dataDirectory, alias, newAlias string) error {
	directory, err := filepath.Abs(dataDirectory)
	if err != nil {
		return err
	}
	for _, kind := range []string{"logs", publicationsDirName} {
		parent := filepath.Join(directory, kind)
		if _, err := os.Lstat(parent); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return err
		}
		if err := protectedfile.ValidateProtectedDirectory(parent, nil); err != nil {
			return fmt.Errorf("cannot move %s: %w", kind, err)
		}
		canonicalParent, err := filepath.EvalSymlinks(parent)
		if err != nil {
			return err
		}
		from, to := filepath.Join(parent, alias), filepath.Join(parent, newAlias)
		source, err := os.Lstat(from)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if source != nil && !source.IsDir() {
			return fmt.Errorf("%s for %q is not a directory", kind, alias)
		}
		if _, err := os.Lstat(to); err == nil {
			// The alias may have belonged to a detached instance. Preserve its files.
			archive, err := os.MkdirTemp(parent, "."+newAlias+"-")
			if err != nil {
				return err
			}
			if err := a.moveDirectory(to, filepath.Join(archive, newAlias)); err != nil {
				return errors.Join(err, os.Remove(archive))
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if source == nil {
			continue
		}
		if err := a.moveDirectory(from, to); err != nil {
			return err
		}
		if kind == publicationsDirName {
			a.publications = append(a.publications, [2]string{from, to})
			if canonicalParent != parent {
				a.publications = append(a.publications, [2]string{
					filepath.Join(canonicalParent, alias), filepath.Join(canonicalParent, newAlias),
				})
			}
			if record, ok := readPublicationRecord(directory, newAlias); ok {
				original := record
				record.Directory = a.publicationPath(record.Directory)
				if record.Directory != original.Directory {
					if err := writePublicationRecord(directory, newAlias, record); err != nil {
						return err
					}
					a.restore = func() error { return writePublicationRecord(directory, newAlias, original) }
				}
			}
		}
	}
	return nil
}

func (a *aliasArtifacts) moveDirectory(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	a.moves = append(a.moves, [2]string{from, to})
	return nil
}

func (a *aliasArtifacts) undo() error {
	var err error
	if a.restore != nil {
		err = a.restore()
	}
	for _, move := range slices.Backward(a.moves) {
		err = errors.Join(err, os.Rename(move[1], move[0]))
	}
	return err
}

func (a *aliasArtifacts) publicationPath(path string) string {
	for _, moved := range a.publications {
		if relative, err := filepath.Rel(moved[0], path); err == nil && filepath.IsLocal(relative) {
			return filepath.Join(moved[1], relative)
		}
	}
	return path
}
