/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package activation

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"brique_engine/engine/security/trust"
	"brique_engine/platform/protectedfile"
)

const requestFile = "requested-generation.json"

// Request records the signed policy explicitly selected by the operator.
type Request struct {
	Generation string `json:"generation"`
	PolicyHash string `json:"policy_hash"`
}

func ReadRequest(directory string, owners []uint32) (Request, bool, error) {
	var request Request
	if _, err := os.Lstat(filepath.Join(directory, requestFile)); errors.Is(err, os.ErrNotExist) {
		return request, false, nil
	}
	raw, err := protectedfile.ReadProtectedFile(directory, requestFile,
		protectedfile.ProtectedFileOptions{MaxBytes: 4096, AllowedOwnerUIDs: owners})
	if err != nil {
		return request, false, err
	}
	if trust.StrictDecodeJSON(raw, &request) != nil || !request.valid() {
		return Request{}, false, errors.New("invalid requested security generation")
	}
	return request, true, nil
}

func WriteRequest(directory string, request Request) error {
	if !request.valid() {
		return errors.New("invalid requested security generation")
	}
	raw, err := json.Marshal(request)
	if err != nil {
		return err
	}
	return protectedfile.WriteProtectedFile(directory, requestFile, raw, 0o600)
}

func (request Request) valid() bool {
	return generationPattern.MatchString(request.Generation) && validHash(request.PolicyHash)
}
