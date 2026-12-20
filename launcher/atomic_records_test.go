/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package launcher

import (
	"os"
	"path/filepath"
	"testing"
)

// The Launcher's records go through the single atomic write (review X7-05): a
// leftover at a fixed temporary name can no longer block or race a write, and
// no staging file is left beside the record.
func TestLauncherRecordsUseTheSingleAtomicWrite(t *testing.T) {
	data := t.TempDir()
	folder := publicationFolder(data, "demo")
	if err := os.MkdirAll(filepath.Join(folder, publicationRecord+".tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writePublicationRecord(data, "demo", PublicationRecord{PublicationID: "p1"}); err != nil {
		t.Fatalf("publication record: %v", err)
	}
	if record, ok := readPublicationRecord(data, "demo"); !ok || record.PublicationID != "p1" {
		t.Fatalf("record read back = %#v, %v", record, ok)
	}

	tokenPath := filepath.Join(data, webUITokenFile)
	if err := os.MkdirAll(tokenPath+".tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	token, err := LoadOrCreateWebUIToken(data)
	if err != nil || len(token) < 32 {
		t.Fatalf("page token: %v", err)
	}
	if info, err := os.Stat(tokenPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", info, err)
	}
	entries, _ := os.ReadDir(filepath.Dir(tokenPath))
	for _, entry := range entries {
		if entry.Name() != filepath.Base(tokenPath) && entry.Name() != filepath.Base(tokenPath)+".tmp" {
			t.Fatalf("a staging file is left beside the token: %s", entry.Name())
		}
	}
}
