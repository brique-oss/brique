//go:build unix

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package matter

import (
	"os"
	"path/filepath"
	"testing"

	"brique_engine/engine/circulation"
)

// The error half of the "code internal" clauses: a Matter directory that cannot be written makes every mutation
// answer internal with an IO reason, and leaves the Matter as it was. Their recovery half (journals rolled forward
// at the next start) is proven by matter_transaction_test.go.
//
//brique:covers matter.write | code internal, reason "failure during IO operation" or "error with file system"
//brique:covers matter.create | code internal, reason "failure during IO operation"
//brique:covers matter.derive | code internal, reason "failure during IO operation"
//brique:covers matter.clone | code internal, reason "failure during IO operation"
//brique:covers matter.truncate | code internal, reason "failure during IO operation"
//brique:covers matter.delete | code internal, reason "failure during IO operation"
//brique:covers matter.append | code internal, reason "failure during IO operation"
func TestMatterMutationsAnswerInternalWhenTheMatterDirectoryCannotBeWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permissions do not bind root")
	}
	for capacity, params := range map[string]func(revision int64) map[string]any{
		"matter.write": func(int64) map[string]any {
			return map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: "changed"}
		},
		"matter.create": func(int64) map[string]any {
			return map[string]any{circulation.KeyMatterID: "fresh", circulation.KeyPayload: "x"}
		},
		"matter.derive": func(int64) map[string]any {
			return map[string]any{circulation.KeyDerivedFrom: "notes", circulation.KeyPayload: "x"}
		},
		"matter.clone": func(int64) map[string]any {
			return map[string]any{circulation.KeySourceMatterID: "notes", circulation.KeyTargetMatterID: "copy"}
		},
		"matter.truncate": func(revision int64) map[string]any { return truncateParams("notes", revision, 5, "bytes", 1) },
		"matter.delete":   func(int64) map[string]any { return map[string]any{circulation.KeyMatterID: "notes"} },
		"matter.append": func(int64) map[string]any {
			return map[string]any{circulation.KeyMatterID: "notes", circulation.KeyData: "more"}
		},
	} {
		t.Run(capacity, func(t *testing.T) {
			c := newMatterContract(t)
			revision := c.create("notes", "txt", "hello")
			directory := filepath.Join(c.root, matterDirName)
			before := c.snapshot()
			if err := os.Chmod(directory, 0o500); err != nil {
				t.Fatal(err)
			}
			resp := c.call(capacity, params(revision))
			if err := os.Chmod(directory, 0o755); err != nil {
				t.Fatal(err)
			}
			if resp.Status != circulation.ValueStatusError || resp.Error == nil {
				t.Fatalf("%s on an unwritable Matter directory succeeded: %+v", capacity, resp.Payload)
			}
			reason, _ := resp.Error.Details[circulation.KeyReason].(string)
			if resp.Error.Code != circulation.ValueCodeInternal ||
				reason != circulation.ValueReasonIOFailure && reason != circulation.ValueReasonFilesystemError {
				t.Fatalf("%s on an unwritable Matter directory: %s %+v", capacity, resp.Status, resp.Error)
			}
			c.unchanged(before, "a failed "+capacity)
		})
	}
}

// A substance file that cannot be examined (here a symbolic link loop) is an IO failure of matter.read, the reason
// its contract names, and not a missing substance.
//
//brique:covers matter.read | code internal, reason algorithm_robustness_failed or "failure during IO operation"
func TestMatterReadAnUnexaminableSubstanceIsAnIOFailure(t *testing.T) {
	c := newMatterContract(t)
	c.create("notes", "txt", "hello")
	substance, ok := c.loop.dataBinPath("notes", "txt")
	if !ok {
		t.Fatal("no substance path")
	}
	if err := os.Remove(substance); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(substance), substance); err != nil {
		t.Fatal(err)
	}
	c.fails(c.call("matter.read", map[string]any{circulation.KeyMatterID: "notes"}), circulation.ValueCodeInternal, circulation.ValueReasonIOFailure)
}
