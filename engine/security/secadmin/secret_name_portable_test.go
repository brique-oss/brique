/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package secadmin

import "testing"

// A secret value is a file: a name Windows reserves or would truncate is refused on every system, so an instance
// copied from macOS or Linux to Windows keeps all its values.
func TestSecretNameIsAFileNameOnEverySystem(t *testing.T) {
	d := secretsDir(t)
	for _, name := range []string{"con", "nul", "aux.key", "com1", "token."} {
		if _, err := d.SecretAdd(name, []byte("v")); err == nil {
			t.Errorf("secret name %q must be refused", name)
		}
	}
	if _, err := d.SecretAdd("api.token", []byte("v")); err != nil {
		t.Fatalf("a portable name is accepted: %v", err)
	}
}
