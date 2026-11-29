/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The `brique.wrapper/1` transport frame (Wrapper.md §13.1, vectors/wrapper_frames.json). The delegation handle it carries is
//! transport authority: it never enters parameters, identity, correlation, logs or hosted code.

use serde::{Deserialize, Serialize};
use serde_json::Value;

use crate::{Envelope, KIND_INTENTION, KIND_RESPONSE, WRAPPER_FRAME_FORMAT};

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct IncomingFrame {
    brique_wrapper_frame: String,
    message: Envelope,
    delegation: String,
}

#[derive(Serialize)]
struct OutgoingFrame<'a, T: Serialize> {
    brique_wrapper_frame: &'a str,
    message: &'a T,
    delegation: &'a str,
}

/// A handle is 32 bytes in unpadded base64url: 43 characters of that alphabet.
pub(crate) fn valid_handle(handle: &str) -> bool {
    handle.len() == 43 && handle.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
}

fn is_brique_kind(kind: &str) -> bool {
    kind == KIND_INTENTION || kind == KIND_RESPONSE
}

/// Decodes a message of the engine: a raw envelope (no handle) or a frame. Returns the envelope and the handle ("" for a raw one).
pub(crate) fn decode(raw: &str) -> Result<(Envelope, String), String> {
    let probe: Value = serde_json::from_str(raw).map_err(|err| err.to_string())?;
    let framed = probe.as_object().map(|object| object.contains_key("brique_wrapper_frame")).unwrap_or(false);
    if !framed {
        let envelope: Envelope = serde_json::from_value(probe).map_err(|err| err.to_string())?;
        return Ok((envelope, String::new()));
    }
    let frame: IncomingFrame = serde_json::from_value(probe).map_err(|err| err.to_string())?;
    if frame.brique_wrapper_frame != WRAPPER_FRAME_FORMAT
        || !valid_handle(&frame.delegation)
        || !is_brique_kind(&frame.message.kind)
    {
        return Err("invalid wrapper frame".into());
    }
    Ok((frame.message, frame.delegation))
}

/// Encodes an envelope for the wire, inside a frame when a handle is given, and enforces the control-message ceiling.
pub(crate) fn encode<T: Serialize>(envelope: &T, kind: &str, delegation: &str) -> Result<String, String> {
    let data = if delegation.is_empty() {
        serde_json::to_string(envelope)
    } else {
        if !valid_handle(delegation) {
            return Err("transport: invalid wrapper delegation handle".into());
        }
        if !is_brique_kind(kind) {
            return Err("transport: delegated payload is not a Brique envelope".into());
        }
        serde_json::to_string(&OutgoingFrame { brique_wrapper_frame: WRAPPER_FRAME_FORMAT, message: envelope, delegation })
    }
    .map_err(|err| format!("transport marshal: {err}"))?;
    if data.len() > crate::CONTROL_MESSAGE_LIMIT_BYTES {
        return Err(format!(
            "control message is {} bytes, limit is {}; store large payloads in Matter substance",
            data.len(),
            crate::CONTROL_MESSAGE_LIMIT_BYTES
        ));
    }
    Ok(data)
}
