package wrapper

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWriteAtomicReplacesAndCleansUpAfterFailedRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "value.json")
	for _, value := range []string{"1", "2"} {
		if err := WriteAtomic(path, []byte(value)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "2" {
		t.Fatalf("read replacement: %q, %v", got, err)
	}
	if err := WriteAtomic(dir, []byte("cannot replace a directory")); err == nil {
		t.Fatal("WriteAtomic succeeded on a directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary file remained in %s: %v, %v", dir, entries, err)
	}
}
