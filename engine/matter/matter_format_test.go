/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package matter_test

import (
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
)

// The format of a matter names its substance file; it must never make a path leave the matter directory (D29, I-08).
func TestMatterFormatCannotLeaveTheMatterDirectory(t *testing.T) {
	h := newEngineN6MatterHarness(t)
	outside := filepath.Join(filepath.Dir(h.rootDir), "outside-secret.key")
	if err := os.WriteFile(outside, []byte("TOP-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	matterDir := filepath.Join(h.rootDir, "workspace", "matter")
	traversal := "x/../../../../outside-secret"

	// A new matter declaring a traversing format is refused, and nothing is created anywhere.
	created := callN6MatterCap(t, h, n6MatterWorkspaceID, "fmt-create", "matter.create", map[string]any{
		circulation.KeyMatterID: "fmt_bad",
		circulation.KeyMatter:   map[string]any{circulation.KeyFunctional: map[string]any{circulation.KeyFormat: traversal}},
		circulation.KeyPayload:  "payload",
	})
	if created.Status == circulation.ValueStatusOK || created.Error == nil || created.Error.Code != circulation.ValueCodeInvalid {
		t.Fatalf("create with a traversing format: status=%q error=%#v", created.Status, created.Error)
	}
	if _, err := os.Stat(filepath.Join(matterDir, "fmt_bad.matter.json")); !os.IsNotExist(err) {
		t.Fatalf("a refused matter was stored: %v", err)
	}
	if matches, _ := filepath.Glob(filepath.Join(filepath.Dir(h.rootDir), "*.tmp")); len(matches) != 0 {
		t.Fatalf("a file was created outside the instance: %v", matches)
	}

	// An existing matter cannot be given a traversing format, nor one with a dot.
	ok := callN6MatterCap(t, h, n6MatterWorkspaceID, "fmt-create-ok", "matter.create", map[string]any{
		circulation.KeyMatterID: "fmt_ok",
		circulation.KeyMatter:   map[string]any{circulation.KeyFunctional: map[string]any{circulation.KeyFormat: "md"}},
		circulation.KeyPayload:  "# title",
	})
	if ok.Status != circulation.ValueStatusOK {
		t.Fatalf("create with format md: status=%q error=%#v", ok.Status, ok.Error)
	}
	for _, format := range []string{traversal, "matter.json", "a/b", "..", ".hidden"} {
		written := callN6MatterWrite(t, h, n6MatterWorkspaceID, "fmt-write-"+format, map[string]any{
			circulation.KeyMatterID:   "fmt_ok",
			circulation.KeyFunctional: map[string]any{circulation.KeyFormat: format},
		})
		if written.Status == circulation.ValueStatusOK || written.Error == nil || written.Error.Code != circulation.ValueCodeInvalid {
			t.Fatalf("write format %q: status=%q error=%#v", format, written.Status, written.Error)
		}
	}
	read := callN6MatterRead(t, h, n6MatterWorkspaceID, "fmt-read-ok", map[string]any{
		circulation.KeyMatterID: "fmt_ok", circulation.KeyReadMode: "data|brique",
	})
	if read.Status != circulation.ValueStatusOK || inlineBytes(t, read.Payload) != "# title" {
		t.Fatalf("the matter changed after refused writes: status=%q payload=%#v", read.Status, read.Payload)
	}

	// A document already on disk with a traversing format (written by hand or by an older engine) is read from inside
	// the matter directory, never from the path it names.
	descriptor := `{"brique":{},"objective":{},"subjective":{},"functional":{"format":"` + traversal + `"}}`
	if err := os.WriteFile(filepath.Join(matterDir, "fmt_disk.matter.json"), []byte(descriptor), 0o600); err != nil {
		t.Fatal(err)
	}
	fromDisk := callN6MatterRead(t, h, n6MatterWorkspaceID, "fmt-read-disk", map[string]any{
		circulation.KeyMatterID: "fmt_disk", circulation.KeyReadMode: "data|brique",
	})
	if fromDisk.Status == circulation.ValueStatusOK && inlineBytes(t, fromDisk.Payload) == "TOP-SECRET" {
		t.Fatal("a stored traversing format read a file outside the instance")
	}
}

// inlineBytes is the inline substance of a matter.read answer.
func inlineBytes(t *testing.T, payload any) string {
	t.Helper()
	data, _ := mustPayloadMapMatter(t, payload)[circulation.KeyData].(map[string]any)
	text, _ := data["bytes"].(string)
	return text
}
