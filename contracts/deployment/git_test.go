/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deployment

import "testing"

func TestGitTransportRequiresAnExplicitHTTPSOrSSHRemote(t *testing.T) {
	tests := map[string]string{
		"https://git.example/instance.git":            "https",
		"ssh://git@git.example:2222/instance.git":     "ssh",
		"https://user:token@git.example/instance.git": "",
		"https://git.example/instance.git?redirect=1": "",
		"ssh://git@git.example/repo%0Aoption":         "",
		"https://git.example":                         "",
		"ssh://git.example/instance.git":              "",
		"ssh://git:token@git.example/instance.git":    "",
		"git@git.example:instance.git":                "",
		"file:///tmp/instance.git":                    "",
		"ext::touch /tmp/marker":                      "",
	}
	for url, want := range tests {
		t.Run(url, func(t *testing.T) {
			got, err := (&Git{URL: url}).Transport()
			if got != want || (err == nil) != (want != "") {
				t.Fatalf("transport = %q, %v, want %q", got, err, want)
			}
		})
	}
}
