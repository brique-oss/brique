/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package manager

import (
	"errors"
	"fmt"
	"strconv"

	"brique_engine/engine/security/activation"
	"brique_engine/engine/security/trust"
	"brique_engine/platform/protectedfile"
)

func (manager *Manager) activateRequested(catalog trust.Catalog) error {
	if manager.closed || manager.active == nil {
		return errors.New("security manager cannot reload")
	}
	request, found, err := activation.ReadRequest(manager.options.SecurityDirectory, manager.options.AllowedOwnerUIDs)
	if err != nil || !found {
		return err
	}
	if request.Generation == manager.generation && request.PolicyHash == manager.active.Trust().Active().PolicyHash() {
		return nil
	}
	raw, err := readPolicyEnvelope(manager.options, request.Generation)
	if err != nil {
		return fmt.Errorf("requested generation %s unavailable: %w", request.Generation, err)
	}
	defer protectedfile.ZeroBytes(raw)
	target, err := trust.VerifyAndDecode(raw, manager.authority)
	if err != nil || target.PolicyHash() != request.PolicyHash || target.InstanceID() != manager.active.InstanceID() ||
		target.PolicyID() != manager.options.PolicyID {
		return fmt.Errorf("requested generation %s does not match the authorized policy", request.Generation)
	}
	targetRevision, _ := strconv.ParseUint(target.Revision(), 10, 64)
	for manager.generation != request.Generation {
		revision, _ := strconv.ParseUint(manager.active.Trust().Active().Revision(), 10, 64)
		if revision >= targetRevision {
			return fmt.Errorf("requested generation %s is not a successor of the active policy", request.Generation)
		}
		var expected *activation.Request
		if targetRevision-revision == 1 {
			expected = &request
		}
		if err := manager.reload(catalog, expected); err != nil {
			return fmt.Errorf("cannot activate requested generation %s: %w", request.Generation, err)
		}
	}
	if request.PolicyHash != manager.active.Trust().Active().PolicyHash() {
		return errors.New("active security policy hash differs from the request")
	}
	if manager.active.Signers().Active().Descriptor().KeyID != manager.options.ExpectedMessageKeyID {
		return errors.New("security signing identity differs from the deployment fingerprint")
	}
	return nil
}
