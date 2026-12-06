// Copyright 2026 Nicolas Cassan
// Licensed under the Apache License, Version 2.0.

package secadmin

import (
	"brique_engine/contracts/securityadmin"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"

	"brique_engine/engine/security/bootstrap"
	"brique_engine/engine/security/trust"
	"brique_engine/platform/protectedfile"
)

const pendingMessageKey = "keys/message-next.pem"

type MessageKey = securityadmin.MessageKey

type MessageKeyStatus = securityadmin.MessageKeyStatus

func (d *Dir) messageKeyHead() (*Generation, error) {
	generations, err := d.Generations()
	if err != nil || len(generations) == 0 {
		return nil, err
	}
	return &generations[len(generations)-1], nil
}

func (d *Dir) MessageKeys(managed bool) (MessageKeyStatus, error) {
	var status MessageKeyStatus
	head, err := d.messageKeyHead()
	if err != nil {
		return status, err
	}
	if head == nil {
		return status, errors.New("install a security generation before managing message keys")
	}
	status.InstalledGeneration = head.Name
	active, err := d.ActiveGeneration()
	if err != nil {
		return status, err
	}
	if active != nil {
		status.ActiveGeneration = active.Name
	}
	document, _, err := d.loadBootstrap(d.bootstrapRel(head.Name))
	if err != nil {
		return status, err
	}
	status.Retained = []MessageKey{}
	for _, signer := range document.MessageSigners {
		key, err := d.publicMessageKey(signer.Config.KeyFile)
		if err != nil || key.ID != signer.ExpectedKeyID {
			return status, fmt.Errorf("message signer %s does not match its stored key", signer.Name)
		}
		if signer.Name == document.ActiveMessageSigner {
			status.InstalledKey = key
		} else {
			status.Retained = append(status.Retained, key)
		}
	}
	if status.InstalledKey.ID == "" {
		return status, errors.New("the installed message signer is missing")
	}
	_, authorityErr := os.Lstat(d.abs(AuthorityKeyFile))
	status.Managed = managed && !d.Carrying() && authorityErr == nil
	if !status.Managed {
		return status, nil
	}
	if _, err := os.Lstat(d.abs(pendingMessageKey)); errors.Is(err, os.ErrNotExist) {
		return status, nil
	} else if err != nil {
		return status, err
	}
	prepared, err := d.publicMessageKey(pendingMessageKey)
	if err != nil {
		return status, err
	}
	if prepared.ID != status.InstalledKey.ID {
		for _, retained := range status.Retained {
			if prepared.ID == retained.ID {
				return status, nil
			}
		}
		status.Prepared = &prepared
	}
	return status, nil
}

// PrepareMessageKey creates a replacement without changing the engine's signer.
// Repeated requests return the same public key so it remains safe to give to peers.
func (d *Dir) PrepareMessageKey() (MessageKey, error) {
	status, err := d.MessageKeys(true)
	if err != nil {
		return MessageKey{}, err
	}
	if !status.Managed {
		return MessageKey{}, errors.New("key rotation requires a local policy authority and machine-local generations")
	}
	if status.Prepared != nil {
		return *status.Prepared, nil
	}
	pem, public, id, err := NewKeyPEM()
	if err != nil {
		return MessageKey{}, err
	}
	defer protectedfile.ZeroBytes(pem)
	if err := d.writeFile(pendingMessageKey, pem, 0o400); err != nil {
		return MessageKey{}, err
	}
	return MessageKey{ID: id, PublicKey: rawBase64.EncodeToString(public)}, nil
}

// DiscardPreparedMessageKey removes only the reviewed, uninstalled replacement.
func (d *Dir) DiscardPreparedMessageKey(id string) error {
	status, err := d.MessageKeys(true)
	if err != nil {
		return err
	}
	if !status.Managed || status.Prepared == nil || status.Prepared.ID != id {
		return errors.New("the prepared key changed; review its public key again")
	}
	return os.Remove(d.abs(pendingMessageKey))
}

// ChangeMessageKey installs the next generation with either a reviewed replacement
// signer or one fewer retained signer. It signs the installed rights, leaving drafts alone.
func (d *Dir) ChangeMessageKey(id string, revoke, reload bool) (*ApplyResult, error) {
	status, err := d.MessageKeys(true)
	if err != nil {
		return nil, err
	}
	if !status.Managed {
		return nil, errors.New("key rotation requires a local policy authority and machine-local generations")
	}
	if status.ActiveGeneration != "" && status.ActiveGeneration != status.InstalledGeneration {
		return nil, errors.New("reload the installed generation before changing the message keys")
	}
	head, err := d.LoadGeneration(status.InstalledGeneration)
	if err != nil {
		return nil, err
	}
	document, authority, err := d.loadBootstrap(d.bootstrapRel(head.Name))
	if err != nil {
		return nil, err
	}
	name := generationName(head.Revision + 1)
	var keyFile string
	if revoke {
		if id == status.InstalledKey.ID {
			return nil, errors.New("activate a replacement before revoking the current key")
		}
		for i, signer := range document.MessageSigners {
			if signer.ExpectedKeyID == id {
				document.MessageSigners = append(document.MessageSigners[:i:i], document.MessageSigners[i+1:]...)
				break
			}
		}
		if len(document.MessageSigners) == len(status.Retained)+1 {
			return nil, errors.New("the key is not a retained signer")
		}
	} else {
		if status.Prepared == nil || status.Prepared.ID != id {
			return nil, errors.New("the prepared key changed; review its public key again")
		}
		if len(document.MessageSigners) >= bootstrap.MaxMessageSigners {
			return nil, errors.New("revoke a retained key before activating another replacement")
		}
		keyFile = "keys/message-" + id + ".pem"
		document.ActiveMessageSigner = "message-" + name
		document.MessageSigners = append(document.MessageSigners, bootstrap.MessageSigner{
			Name: document.ActiveMessageSigner, Purpose: "message-signing", Provider: "file", ExpectedKeyID: id,
			Config: bootstrap.MessageSignerConfig{KeyFile: keyFile},
		})
	}
	policy := head.Policy
	policy.Revision = strconv.FormatUint(head.Revision+1, 10)
	policy.PreviousPolicyHash = head.Hash
	policy.IssuedAt = d.now().Format("2006-01-02T15:04:05Z")
	envelope, err := d.sign(policy, authority)
	if err != nil {
		return nil, err
	}
	decoded, err := trust.VerifyAndDecode(envelope, authority)
	if err != nil {
		return nil, err
	}
	if err := preflight(&head, decoded); err != nil {
		return nil, err
	}
	encoded, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return nil, err
	}
	if keyFile != "" {
		pem, err := d.readProtected(pendingMessageKey, 16<<10)
		if err != nil {
			return nil, err
		}
		defer protectedfile.ZeroBytes(pem)
		if err := d.writeFile(keyFile, pem, 0o400); err != nil {
			return nil, err
		}
	}
	if err := d.install(name, append(encoded, '\n'), envelope); err != nil {
		return nil, err
	}
	if keyFile != "" {
		_ = os.Remove(d.abs(pendingMessageKey)) // Safe to retry if the prepared copy still exists.
	}
	result := &ApplyResult{Generation: name, Revision: head.Revision + 1, Hash: decoded.PolicyHash()}
	if reload {
		result.Reloaded, result.ReloadNote = d.signalEngine()
	}
	return result, nil
}

// ReloadMessageKeys requests adoption of the already installed generation.
func (d *Dir) ReloadMessageKeys(generation string) (string, error) {
	status, err := d.MessageKeys(true)
	if err != nil {
		return "", err
	}
	if !status.Managed || generation != status.InstalledGeneration {
		return "", errors.New("reload the currently installed local generation")
	}
	if generation == status.ActiveGeneration {
		return "The installed generation is already selected.", nil
	}
	_, note := d.signalEngine()
	return note, nil
}

func (d *Dir) publicMessageKey(path string) (MessageKey, error) {
	public, err := d.messagePublicKeyFrom(path, true)
	if err != nil {
		return MessageKey{}, err
	}
	id, err := trust.SigningKeyID(public)
	return MessageKey{ID: id, PublicKey: rawBase64.EncodeToString(public)}, err
}
