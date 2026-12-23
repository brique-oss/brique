/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
)

func archiveTree(writer *tar.Writer, name, source string) error {
	return archiveTreeFiltered(writer, name, source, nil)
}

func archiveTreeFiltered(writer *tar.Writer, name, source string, skip func(string, fs.DirEntry) bool) error {
	return filepath.WalkDir(source, func(file string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if file != source && skip != nil && skip(file, entry) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		relative, err := filepath.Rel(source, file)
		if err != nil {
			return err
		}
		archiveName := path.Join(name, filepath.ToSlash(relative))
		if !validBackupEntry(archiveName) {
			return fmt.Errorf("backup cannot preserve path %q", archiveName)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		var link string
		switch {
		case info.IsDir(), info.Mode().IsRegular():
		case info.Mode()&os.ModeSymlink != 0:
			link, err = os.Readlink(file)
			if err != nil || !archiveLinkWithinTree(archiveName, link) {
				return fmt.Errorf("backup cannot preserve link %q outside its tree", archiveName)
			}
		default:
			return fmt.Errorf("backup cannot preserve special file %q", archiveName)
		}
		header, err := tar.FileInfoHeader(info, link)
		if err != nil {
			return err
		}
		if header.Mode&^0o777 != 0 && header.Typeflag != tar.TypeSymlink {
			return fmt.Errorf("backup cannot preserve special permissions on %q", archiveName)
		}
		header.Name = archiveName
		if !info.Mode().IsRegular() {
			header.Mode = portableArchiveMode(runtime.GOOS, info, header.Mode, nil)
			return writer.WriteHeader(header)
		}
		input, err := os.Open(file)
		if err != nil {
			return err
		}
		defer input.Close()
		opened, err := input.Stat()
		if err != nil || !os.SameFile(info, opened) || info.Size() != opened.Size() {
			return fmt.Errorf("file changed while taking a cold backup: %s", archiveName)
		}
		head := make([]byte, 4)
		count, _ := input.ReadAt(head, 0)
		header.Mode = portableArchiveMode(runtime.GOOS, info, header.Mode, head[:count])
		if err := writer.WriteHeader(header); err != nil {
			return err
		}
		_, err = io.Copy(writer, input)
		return err
	})
}

func archiveLinkWithinTree(name, link string) bool {
	if link == "" || path.IsAbs(link) || strings.ContainsAny(link, "\\\x00:") {
		return false
	}
	top, _, _ := strings.Cut(name, "/")
	if top != "instance" {
		return false
	}
	destination := path.Join(path.Dir(name), link)
	return destination == top || strings.HasPrefix(destination, top+"/")
}

func extractColdArchive(reader io.Reader, target string) error {
	root, err := os.OpenRoot(target)
	if err != nil {
		return err
	}
	defer root.Close()
	entries := map[string]byte{".": tar.TypeDir}
	var directories []tar.Header
	archive := tar.NewReader(reader)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(header.Name, "/")
		if !validBackupEntry(name) || entries[name] != 0 || entries[path.Dir(name)] != tar.TypeDir ||
			header.Mode < 0 || header.Mode&^0o777 != 0 || header.Uid < 0 || header.Gid < 0 {
			return errors.New("invalid or duplicate backup archive entry")
		}
		entries[name] = header.Typeflag
		header.Name = name
		switch header.Typeflag {
		case tar.TypeDir:
			if err := root.Mkdir(name, 0o700); err != nil {
				return err
			}
			directories = append(directories, *header)
			continue
		case tar.TypeReg:
			if err := extractBackupFile(root, name, archive); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if !archiveLinkWithinTree(name, header.Linkname) {
				return errors.New("backup symlink escapes its tree")
			}
			if err := root.Symlink(header.Linkname, name); err != nil {
				return err
			}
		default:
			return errors.New("unsupported backup archive entry")
		}
		if err := restoreArchiveMetadata(root, *header); err != nil {
			return err
		}
	}
	for i := len(directories) - 1; i >= 0; i-- {
		if err := restoreArchiveMetadata(root, directories[i]); err != nil {
			return err
		}
	}
	return nil
}

func validBackupEntry(name string) bool {
	if !fs.ValidPath(name) || strings.ContainsAny(name, "\\\x00:") {
		return false
	}
	top, _, nested := strings.Cut(name, "/")
	switch top {
	case "instance", "machine", "publication", "proxy":
		return true
	case "deployment.json", RuntimeManifestName:
		return !nested
	default:
		return false
	}
}

func extractBackupFile(root *os.Root, name string, reader io.Reader) error {
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(file, reader)
	return errors.Join(copyErr, file.Sync(), file.Close())
}

func restoreArchiveMetadata(root *os.Root, header tar.Header) error {
	info, err := root.Lstat(header.Name)
	if err != nil {
		return err
	}
	actual, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	if actual.Uid != header.Uid || actual.Gid != header.Gid {
		if err := root.Lchown(header.Name, header.Uid, header.Gid); err != nil {
			return fmt.Errorf("restore owner of %s: %w", header.Name, err)
		}
	}
	if header.Typeflag == tar.TypeSymlink {
		return nil
	}
	if err := root.Chmod(header.Name, fs.FileMode(header.Mode)); err != nil {
		return err
	}
	if !header.ModTime.IsZero() {
		if err := root.Chtimes(header.Name, header.ModTime, header.ModTime); err != nil {
			return err
		}
	}
	if header.Typeflag == tar.TypeDir {
		directory, err := root.Open(header.Name)
		if err != nil {
			return err
		}
		return errors.Join(directory.Sync(), directory.Close())
	}
	return nil
}

// portableArchiveMode is the mode an archive gives an entry, for a Linux destination as for this computer. macOS
// and Linux keep the file's own mode. Windows has none: every file reads 0666 and every directory 0777, without an
// executable bit, so a Linux binary or a script sent from Windows would arrive writable by all and not executable.
// There a directory is 0755, a file 0644, and 0755 when it is a program: an ELF binary or a script starting with #!.
func portableArchiveMode(goos string, info fs.FileInfo, mode int64, head []byte) int64 {
	if goos != "windows" {
		return mode
	}
	if info.IsDir() {
		return 0o755
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return 0o777
	}
	if looksExecutable(head) {
		return 0o755
	}
	return 0o644
}

// looksExecutable reports whether content starts as a program: an ELF binary or a script with its interpreter line.
func looksExecutable(head []byte) bool {
	return strings.HasPrefix(string(head), "\x7fELF") || strings.HasPrefix(string(head), "#!")
}
