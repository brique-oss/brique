/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"io/fs"
	"testing"
	"time"
)

type fakeFileInfo struct {
	mode fs.FileMode
}

func (info fakeFileInfo) Name() string       { return "f" }
func (info fakeFileInfo) Size() int64        { return 0 }
func (info fakeFileInfo) Mode() fs.FileMode  { return info.mode }
func (info fakeFileInfo) ModTime() time.Time { return time.Time{} }
func (info fakeFileInfo) IsDir() bool        { return info.mode.IsDir() }
func (info fakeFileInfo) Sys() any           { return nil }

func TestArchiveModeFromWindowsIsThatOfAUnixTree(t *testing.T) {
	file, directory := fakeFileInfo{mode: 0o666}, fakeFileInfo{mode: fs.ModeDir | 0o777}
	cases := []struct {
		name string
		info fs.FileInfo
		head []byte
		want int64
	}{
		{"a directory is not writable by all", directory, nil, 0o755},
		{"a data file is not writable by all", file, []byte(`{"a"`), 0o644},
		{"a Linux binary stays executable", file, []byte("\x7fELF"), 0o755},
		{"a script stays executable", file, []byte("#!/b"), 0o755},
		{"an empty file", file, nil, 0o644},
	}
	for _, c := range cases {
		if got := portableArchiveMode("windows", c.info, int64(c.info.Mode().Perm()), c.head); got != c.want {
			t.Errorf("%s: got %o, want %o", c.name, got, c.want)
		}
	}
	// macOS and Linux keep the file's own mode, executable bit included.
	if got := portableArchiveMode("linux", fakeFileInfo{mode: 0o600}, 0o600, []byte("#!/b")); got != 0o600 {
		t.Errorf("linux: got %o", got)
	}
}
