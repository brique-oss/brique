// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package launcher

import (
	"reflect"
	"testing"
)

func TestSecurityArgumentsCoverAdministrationCommands(t *testing.T) {
	tests := []struct {
		name   string
		action string
		form   securityForm
		want   []string
	}{
		{"add key", "principal-key-add", securityForm{Principal: "service.api", Key: "ed25519:public", NotBefore: "2027-01-01T00:00:00Z"}, []string{"principal", "key", "add", "service.api", "ed25519:public", "--not-before=2027-01-01T00:00:00Z"}},
		{"remove key", "principal-key-remove", securityForm{Principal: "service.api", Key: "sha256:key"}, []string{"principal", "key", "remove", "service.api", "sha256:key"}},
		{"disable", "principal-disable", securityForm{Principal: "user.alice"}, []string{"principal", "disable", "user.alice"}},
		{"encryption", "principal-encryption", securityForm{Principal: "service.api", Mode: "required"}, []string{"principal", "encryption", "service.api", "required"}},
		{"rate", "principal-limits", securityForm{Principal: "service.api", Mode: "rate", Rate: "25", Burst: "50"}, []string{"principal", "limits", "service.api", "25", "50"}},
		{"chain", "principal-limits", securityForm{Principal: "service.api", Mode: "chain", Rate: "12", Depth: "4"}, []string{"principal", "limits", "service.api", "chain", "12", "--depth=4"}},
		{"grant", "grant", securityForm{Principal: "service.api", Verb: "call", Target: "/ctx/capacity/run, /ctx/capacity/read", Except: "/ctx/capacity/run/private, /ctx/capacity/run/admin", Actor: "worker", Owner: "local.owner"}, []string{"grant", "add", "service.api", "call", "/ctx/capacity/run", "/ctx/capacity/read", "--except=/ctx/capacity/run/private", "--except=/ctx/capacity/run/admin", "--actor=worker", "--as-owner=local.owner"}},
		{"remove grant", "grant-remove", securityForm{Principal: "service.api", Rank: "2", Actor: "worker"}, []string{"grant", "remove", "service.api", "2", "--actor=worker"}},
		{"peer", "peer-add", securityForm{Principal: "remote", Audience: "other", Interface: "outerCtx", URL: "https://peer:8443"}, []string{"peer", "add", "remote", "--audience=other", "--interface=outerCtx", "--target=https://peer:8443"}},
		{"peer machine", "peer-endpoint-add", securityForm{Principal: "remote", Name: "primary", URL: "https://peer:8443", Key: "key-one, key-two"}, []string{"peer", "add", "remote", "--name=primary", "--target=https://peer:8443", "--key=key-one", "--key=key-two"}},
		{"edit destination", "peer-update", securityForm{Principal: "remote", Endpoint: "primary", Name: "server", URL: "https://peer:8443", Key: "key-one", Audience: "other", Interface: "outerCtx"}, []string{"peer", "update", "remote", "primary", "--name=server", "--target=https://peer:8443", "--audience=other", "--interface=outerCtx", "--key=key-one"}},
		{"diagnose destination", "peer-diagnose", securityForm{Principal: "remote", Endpoint: "server"}, nil},
		{"inventory", "inventory", securityForm{}, []string{"overview", "--json"}},
		{"message key status", "key-status", securityForm{}, []string{"key", "status"}},
		{"prepare message key", "key-prepare", securityForm{}, []string{"key", "prepare"}},
		{"activate message key", "key-activate", securityForm{Key: "replacement"}, []string{"key", "activate", "replacement", "--reload"}},
		{"revoke message key", "key-revoke", securityForm{Key: "previous"}, []string{"key", "revoke", "previous", "--reload"}},
		{"discard message key", "key-discard", securityForm{Key: "replacement"}, []string{"key", "discard", "replacement"}},
		{"revoke principal key", "principal-key-revoke", securityForm{Principal: "remote", Key: "previous"}, []string{"principal", "key", "revoke", "remote", "previous"}},
		{"HTTPS state", "tls-state", securityForm{}, []string{"tls", "show", "--json"}},
		{"public identity", "identity-info", securityForm{}, []string{"key", "show", "--json"}},
		{"inspect certificate from upload", "tls-inspect", securityForm{Value: "public PEM"}, []string{"tls", "inspect", "--json", "-"}},
		{"trust inspected certificate", "tls-trust", securityForm{Value: "public PEM", Fingerprint: "abababababababababababababababababababababababababababababababab"}, []string{"tls", "trust", "--fingerprint", "abababababababababababababababababababababababababababababababab", "-"}},
		{"secret", "secret-add", securityForm{Name: "token", Value: "not-an-argument"}, []string{"secret", "add", "token"}},
		{"provider credential", "provider-add", securityForm{Name: "anthropic", Value: "not-an-argument", Wrapper: "llm"}, nil},
		{"connection model key", "model-credential", securityForm{Name: "example", Value: "sk-not-an-argument", Connection: &modelConnection{Protocol: "openai-chat", BaseURL: "https://api.example.com/v1", Authentication: "api_key"}}, nil},
		{"model key status", "model-credentials", securityForm{Providers: map[string]*modelConnection{"anthropic": nil}}, nil},
		{"protect", "protect-add", securityForm{Target: "/ctx/capacity/admin"}, []string{"protect", "add", "/ctx/capacity/admin"}},
		{"wrapper file", "wrapper-file-install", securityForm{Wrapper: "api", Name: "config.json", Path: "/tmp/config.json"}, []string{"wrapper-file", "install", "api", "config.json", "/tmp/config.json"}},
		{"tls", "tls-init", securityForm{Hosts: "localhost, 127.0.0.1", Address: "127.0.0.1:8443", Days: "90", Force: true}, []string{"tls", "init", "--host=localhost", "--host=127.0.0.1", "--addr=127.0.0.1:8443", "--days=90", "--force"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := securityArguments(test.action, test.form)
			if err != nil {
				t.Fatalf("securityArguments: %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("arguments = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestSecurityArgumentsRejectUnsafeOrIncompleteInput(t *testing.T) {
	tests := []struct {
		action string
		form   securityForm
	}{
		{"principal-key-add", securityForm{Principal: "service.api", Key: "--help"}},
		{"key-activate", securityForm{Key: "--help"}},
		{"tls-trust", securityForm{Path: "/tmp/alice.pem", Value: "public PEM", Fingerprint: "abababababababababababababababababababababababababababababababab"}},
		{"tls-trust", securityForm{Path: "/tmp/alice.pem", Fingerprint: "abababababababababababababababababababababababababababababababab"}},
		{"tls-trust", securityForm{Value: "public PEM"}},
		{"tls-trust", securityForm{Value: "public PEM", Fingerprint: "--help"}},
		{"tls-inspect", securityForm{Path: "/tmp/alice.pem"}},
		{"principal-limits", securityForm{Principal: "service.api", Mode: "rate", Rate: "0"}},
		{"grant", securityForm{Principal: "service.api", Verb: "call", Target: "relative"}},
		{"peer-add", securityForm{Principal: "remote", Audience: "other", Interface: "outerCtx"}},
		{"peer-update", securityForm{Principal: "remote", Endpoint: "-x", Name: "server", URL: "https://peer:8443", Key: "key-one"}},
		{"peer-diagnose", securityForm{Principal: "https://127.0.0.1", Endpoint: "server"}},
		{"secret-add", securityForm{Name: "token"}},
		{"provider-add", securityForm{Name: "anthropic", Value: "key-without-wrapper"}},
		{"model-credential", securityForm{Name: "example", Value: "key"}},
		{"model-credential", securityForm{Name: "anthropic", Value: "key"}},
		{"model-credential", securityForm{Name: "local", Value: "key", Connection: &modelConnection{Protocol: "openai-chat", BaseURL: "http://127.0.0.1:11434/v1", Authentication: "none"}}},
		{"model-credential", securityForm{Name: "anthropic", Value: "two\nlines"}},
		{"model-credentials", securityForm{Providers: map[string]*modelConnection{"Bad Name": nil}}},
		{"tls-init", securityForm{Hosts: ""}},
	}
	for _, test := range tests {
		if args, err := securityArguments(test.action, test.form); err == nil {
			t.Errorf("securityArguments(%q) accepted %#v as %#v", test.action, test.form, args)
		}
	}
}
