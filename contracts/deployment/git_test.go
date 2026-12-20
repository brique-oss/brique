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

// One parser: the scp form Git hosts offer is recorded as an ssh:// URL, anything Transport refuses is refused before
// a deployment starts (review F-03, X7-02).
func TestNormalizeGitURLAcceptsTheScpFormAndNothingTransportRefuses(t *testing.T) {
	tests := map[string]string{
		"git@github.com:me/repo.git":              "ssh://git@github.com/me/repo.git",
		" git@git.example:/srv/repo.git ":         "ssh://git@git.example/srv/repo.git",
		"https://git.example/instance.git":        "https://git.example/instance.git",
		"ssh://git@git.example:2222/instance.git": "ssh://git@git.example:2222/instance.git",
		"github.com:me/repo.git":                  "",
		"git@github.com":                          "",
		"https://user:token@git.example/i.git":    "",
		"Git@github.com:me/repo.git":              "",
		"git@host/x:repo":                         "",
		"ext::touch /tmp/marker":                  "",
	}
	for raw, want := range tests {
		got, err := NormalizeGitURL(raw)
		if got != want || (err == nil) != (want != "") {
			t.Fatalf("NormalizeGitURL(%q) = %q, %v, want %q", raw, got, err, want)
		}
	}
	host, port, err := (&Git{URL: "ssh://git@git.example:2222/instance.git"}).SSHHost()
	if host != "git.example" || port != "2222" || err != nil {
		t.Fatalf("SSHHost = %s %s %v", host, port, err)
	}
	if _, _, err := (&Git{URL: "https://git.example/instance.git"}).SSHHost(); err == nil {
		t.Fatal("an HTTPS URL gave an SSH host")
	}
}
