/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// Package securityadmin is what BriqueSec reports as JSON about an instance's identity, its message signing keys and
// its HTTPS certificates (brique-sec identity show, key show --json, tls show --json, tls inspect). It is the contract
// between brique-sec and its readers, the Launcher first: they decode it without importing the security engine, so a
// Launcher reads the output of any runtime that keeps these fields. It carries public facts only, never a secret.
package securityadmin

import "time"

// Identity is the public identity of an instance.
type Identity struct {
	InstanceID string `json:"instance_id"`
	// MessageKeyID and MessagePublicKey identify the key that signs what this instance
	// sends; a peer registers MessagePublicKey with "principal add --key".
	MessageKeyID     string `json:"message_key_id"`
	MessagePublicKey string `json:"message_public_key"`
	// AuthorityKeyID and AuthorityPublicKey identify the key that signs this instance's
	// policies; the public key is what "init --strict --authority-public" expects.
	AuthorityKeyID     string `json:"authority_key_id"`
	AuthorityPublicKey string `json:"authority_public_key"`
}

// MessageKey is one message signing key, by its identifier and its public key.
type MessageKey struct {
	ID        string `json:"id"`
	PublicKey string `json:"public_key"`
}

// MessageKeyStatus is the signing key of the latest installed generation, the keys retained to verify older
// messages and the replacement prepared, if any.
type MessageKeyStatus struct {
	InstalledGeneration string       `json:"installed_generation"`
	ActiveGeneration    string       `json:"active_generation,omitempty"`
	InstalledKey        MessageKey   `json:"installed_key"`
	Retained            []MessageKey `json:"retained"`
	Prepared            *MessageKey  `json:"prepared,omitempty"`
	Managed             bool         `json:"managed"`
}

// TLSInfo describes the machine's own HTTPS certificate.
type TLSInfo struct {
	CertPath    string    `json:"cert_path"`
	KeyPath     string    `json:"key_path"`
	Hosts       []string  `json:"hosts"`
	NotAfter    time.Time `json:"not_after"`
	Fingerprint string    `json:"fingerprint"`
	Trusted     int       `json:"trusted"`
}

// TLSStatus is the HTTPS state of the machine: its own certificate, nil when it has none, and the
// peer certificates it accepts.
type TLSStatus struct {
	Certificate *TLSInfo         `json:"certificate"`
	Trusted     []TLSCertificate `json:"trusted"`
}

// TLSCertificate describes one certificate, offered or accepted; Problem says why it would not be usable.
type TLSCertificate struct {
	Subject     string    `json:"subject"`
	Hosts       []string  `json:"hosts"`
	NotBefore   time.Time `json:"not_before"`
	NotAfter    time.Time `json:"not_after"`
	Fingerprint string    `json:"fingerprint"`
	Problem     string    `json:"problem,omitempty"`
}
