/*
 * Copyright 2026 Nicolas Cassan
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package secadmin

import (
	"brique_engine/contracts/securityadmin"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"fmt"

	"brique_engine/engine/security/bootstrap"
	"brique_engine/engine/security/trust"
	"brique_engine/platform/protectedfile"
)

type Identity = securityadmin.Identity

// Identity derives the public keys of the instance from its message key file and its
// bootstrap, without writing anything.
func (d *Dir) Identity() (*Identity, error) {
	src, err := d.LoadSource()
	if err != nil {
		return nil, err
	}
	generation, err := d.ActiveGeneration()
	if err != nil {
		return nil, err
	}
	if generation == nil {
		generation, err = d.messageKeyHead()
		if err != nil {
			return nil, err
		}
	}
	name := ""
	if generation != nil {
		name = generation.Name
	}
	document, authority, err := d.loadBootstrap(d.bootstrapRel(name))
	if err != nil {
		return nil, err
	}
	for _, signer := range document.MessageSigners {
		if signer.Name != document.ActiveMessageSigner {
			continue
		}
		key, err := d.publicMessageKey(signer.Config.KeyFile)
		if err != nil || key.ID != signer.ExpectedKeyID {
			return nil, fmt.Errorf("the active message signer does not match its stored key")
		}
		return &Identity{InstanceID: src.InstanceID, MessageKeyID: key.ID, MessagePublicKey: key.PublicKey,
			AuthorityKeyID: authority.KeyID, AuthorityPublicKey: rawBase64.EncodeToString(authority.PublicKey)}, nil
	}
	return nil, fmt.Errorf("the active message signer is missing")
}

// VerifyDeploymentKey checks that the signing key a deployment pins is the active signer of its latest installed
// generation, the one its engine starts with, and that the stored key matches it. After a key rotation the active
// signer is the activated key, no longer the original message key file. Before any generation, the original key
// file is the identity.
func (d *Dir) VerifyDeploymentKey(expected string) error {
	head, err := d.messageKeyHead()
	if err != nil {
		return err
	}
	if head == nil {
		public, err := d.messagePublicKey(true)
		if err != nil {
			return err
		}
		keyID, err := trust.SigningKeyID(public)
		if err != nil || keyID != expected {
			return fmt.Errorf("security signing identity differs from the deployment fingerprint")
		}
		return nil
	}
	document, _, err := d.loadBootstrap(d.bootstrapRel(head.Name))
	if err != nil {
		return err
	}
	for _, signer := range document.MessageSigners {
		if signer.Name != document.ActiveMessageSigner {
			continue
		}
		key, err := d.publicMessageKey(signer.Config.KeyFile)
		if err != nil || key.ID != signer.ExpectedKeyID {
			return fmt.Errorf("the active message signer does not match its stored key")
		}
		if key.ID != expected {
			return fmt.Errorf("security signing identity differs from the deployment fingerprint")
		}
		return nil
	}
	return fmt.Errorf("the active message signer is missing")
}

// VerifyActivationIdentity validates the signer selected by a stored generation.
func (d *Dir) VerifyActivationIdentity(generation, instanceID, expected string) error {
	if !generationPattern.MatchString(generation) {
		return fmt.Errorf("invalid activation generation")
	}
	candidate, err := bootstrap.Load(bootstrap.Options{
		SecurityDirectory: d.Root, BootstrapFile: d.bootstrapRel(generation),
		Generation: generation, RequireReadOnlyKeyFiles: true,
	})
	if err != nil {
		return err
	}
	defer candidate.Close()
	if candidate.InstanceID() != instanceID || candidate.Signers().Active().Descriptor().KeyID != expected {
		return fmt.Errorf("active generation identity differs from the deployment")
	}
	return nil
}

func (d *Dir) messagePublicKey(readOnly bool) (ed25519.PublicKey, error) {
	return d.messagePublicKeyFrom(MessageKeyFile, readOnly)
}

func (d *Dir) messagePublicKeyFrom(path string, readOnly bool) (ed25519.PublicKey, error) {
	raw, err := protectedfile.ReadProtectedFile(d.Root, path, protectedfile.ProtectedFileOptions{
		MaxBytes: 16 << 10, RequireOwnerReadOnly: readOnly,
	})
	if err != nil {
		return nil, fmt.Errorf("message key unavailable or unsafe: %w", err)
	}
	defer protectedfile.ZeroBytes(raw)
	return publicKeyFromPEM(raw)
}

func publicKeyFromPEM(pemBytes []byte) (ed25519.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, fmt.Errorf("message key is not a PKCS #8 PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	protectedfile.ZeroBytes(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("message key is not a PKCS #8 key")
	}
	private, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("message key is not an Ed25519 key")
	}
	defer protectedfile.ZeroBytes(private)
	public, ok := private.Public().(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("message key has no public half")
	}
	return append(ed25519.PublicKey(nil), public...), nil
}
