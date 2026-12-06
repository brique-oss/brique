/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

package deployment

const ColdCheckpointFormat = "brique.cold-checkpoint/1"

type ColdCheckpoint struct {
	Format           string `json:"format"`
	SigningKeyID     string `json:"signing_key_id"`
	ActiveGeneration string `json:"active_generation"`
	ActivationDigest string `json:"activation_digest"`
	ReplayDigest     string `json:"replay_digest"`
	RequestedDigest  string `json:"requested_digest,omitempty"`
}
