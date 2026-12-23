/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

mod engine;
mod failures;
mod file_modes;
mod replace_retry;
mod lease_proxy;
mod lease_redirect;
mod leases;
mod lock_order;
mod matter_client;
mod redaction;
mod scheduler;
mod threads;
mod thread_reuse;
mod transit;
mod transit_values;
mod vectors;

use std::path::PathBuf;

use serde_json::Value;

/// A corpus of `templates/instance/wrapper/vectors`, shared by every runtime.
pub(crate) fn vector(name: &str) -> Value {
    let path = PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../../vectors").join(name);
    let text = std::fs::read_to_string(&path).unwrap_or_else(|err| panic!("{}: {err}", path.display()));
    serde_json::from_str(&text).unwrap_or_else(|err| panic!("{}: {err}", path.display()))
}
