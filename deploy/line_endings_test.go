/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deploy

import (
	"bytes"
	"io/fs"
	"testing"
)

// The launcher embeds these files and runs them on a Linux server: a CRLF checkout (Git for Windows without the
// repository's .gitattributes) would embed scripts that stop at their first line.
func TestEmbeddedDeploymentFilesHaveUnixLineEndings(t *testing.T) {
	err := fs.WalkDir(Files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		raw, err := Files.ReadFile(name)
		if err != nil {
			return err
		}
		if bytes.Contains(raw, []byte("\r\n")) {
			t.Errorf("%s has CRLF line endings: check it out with the repository's .gitattributes (eol=lf)", name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
