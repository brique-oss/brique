//go:build unix

/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package secadmin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A security directory opened to group or others is named as such by doctor, not as ".".
func TestDoctorNamesTheSecurityDirectoryOpenToOthers(t *testing.T) {
	d := initSolo(t)
	if err := os.Chmod(d.Root, 0o755); err != nil {
		t.Fatal(err)
	}
	want := "the security directory " + filepath.Base(d.Root) + "/ is accessible by group or others (mode 755); expected 0700"
	for _, finding := range d.Doctor("") {
		if finding.Severity == SeverityError && finding.Message == want {
			return
		}
		if strings.HasPrefix(finding.Message, ". ") {
			t.Fatalf("doctor names the security directory %q", finding.Message)
		}
	}
	t.Fatalf("doctor does not report %q", want)
}
