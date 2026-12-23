/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The MCP authority is an Ed25519 signature the engine verifies: whatever the version of the crates, the same seed and
//! message give the same signature, and its base64url form is the one the engine reads. RFC 8032 §7.1, test 2.

use base64::Engine as _;
use ed25519_dalek::Signer;

fn hex(text: &str) -> Vec<u8> {
    (0..text.len()).step_by(2).map(|i| u8::from_str_radix(&text[i..i + 2], 16).unwrap()).collect()
}

#[test]
fn the_signature_is_the_rfc_8032_one_whatever_the_crate_version() {
    let seed: [u8; 32] = hex("4ccd089b28ff96da9db6c346ec114e0f5b8a319f35aba624da8cf6ed4fb8a6fb").try_into().unwrap();
    let key = ed25519_dalek::SigningKey::from_bytes(&seed);
    assert_eq!(key.verifying_key().to_bytes().to_vec(), hex("3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c"));
    let signature = key.sign(&hex("72"));
    assert_eq!(
        signature.to_bytes().to_vec(),
        hex("92a009a9f0d4cab8720e820b5f642540a2b27b5416503f8fb3762223ebdb69da085ac1e43e15996e458f3613d0f11d8c387b2eaeb4302aeeb00d291612bb0c00")
    );
    let encoded = base64::engine::general_purpose::URL_SAFE_NO_PAD.encode(signature.to_bytes());
    assert_eq!(encoded.len(), 86);
    assert!(!encoded.contains('=') && !encoded.contains('+') && !encoded.contains('/'));
}
