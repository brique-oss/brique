/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package wire

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"strings"

	"brique_engine/engine/security/seal"
	"brique_engine/engine/security/signer"
	"brique_engine/engine/security/trust"
)

const (
	encryptedIntentionFileFormat  = "brique-encrypted-intention-file"
	encryptedIntentionFileVersion = "1"
	intentionFileBinding          = encryptedIntentionFileFormat + "\x00" + encryptedIntentionFileVersion
	intentionFileJSON             = `{"format":"` + encryptedIntentionFileFormat + `","version":"` + encryptedIntentionFileVersion + `","ciphertext":""}`
)

var ErrIntentionFileTooLarge = errors.New("encrypted intention file exceeds bounds")

type encryptedIntentionFile struct {
	Format     string `json:"format"`
	Version    string `json:"version"`
	Ciphertext string `json:"ciphertext"`
}

// SealIntentionFile encrypts the complete signed envelope, including its
// protected header and signature, using a distinct HPKE context.
func SealIntentionFile(signedEnvelope []byte, recipient ed25519.PublicKey, limit int) ([]byte, error) {
	if len(signedEnvelope) > MaxEnvelopeBytes ||
		len(intentionFileJSON)+rawBase64.EncodedLen(len(signedEnvelope)+seal.Overhead) > min(limit, MaxEnvelopeBytes) {
		return nil, ErrIntentionFileTooLarge
	}
	ciphertext, err := seal.Seal(recipient, []byte(intentionFileBinding), signedEnvelope)
	if err != nil {
		return nil, err
	}
	return json.Marshal(encryptedIntentionFile{
		Format: encryptedIntentionFileFormat, Version: encryptedIntentionFileVersion,
		Ciphertext: rawBase64.EncodeToString(ciphertext),
	})
}

// OpenIntentionFile returns the signed envelope for verification. A legacy
// file carries the signed envelope directly. Only the strict file verifier
// can authenticate either result.
func OpenIntentionFile(ctx context.Context, data []byte, recipients *signer.Set) ([]byte, error) {
	if len(data) == 0 || len(data) > MaxEnvelopeBytes || recipients == nil {
		return nil, ErrAuthentication
	}
	var header struct {
		Format json.RawMessage `json:"format"`
	}
	if err := json.Unmarshal(data, &header); err != nil {
		return nil, ErrAuthentication
	}
	if len(header.Format) == 0 {
		return data, nil
	}
	var encrypted encryptedIntentionFile
	if err := trust.StrictDecodeJSON(data, &encrypted); err != nil ||
		encrypted.Format != encryptedIntentionFileFormat || encrypted.Version != encryptedIntentionFileVersion {
		return nil, ErrAuthentication
	}
	if strings.ContainsAny(encrypted.Ciphertext, "\r\n") {
		return nil, ErrAuthentication
	}
	ciphertext, err := rawBase64.Strict().DecodeString(encrypted.Ciphertext)
	if err != nil || len(ciphertext) <= seal.Overhead {
		return nil, ErrAuthentication
	}
	plaintext, err := recipients.OpenFile(ctx, []byte(intentionFileBinding), ciphertext)
	if err != nil {
		return nil, ErrAuthentication
	}
	return plaintext, nil
}
