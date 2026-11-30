/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Substrate of the agentic_core wrapper (code/agentic_core_python/substrate): the access port to the engine, the optimistic-
//! concurrency loop, the per-continuity critical-section locks and the schema validation that the engine itself does not perform.

pub mod authority;
pub mod cas;
pub mod continuity_store;
pub mod controls;
pub mod conversation;
pub mod disposition;
pub mod errors;
pub mod event;
pub mod evocation;
pub mod families;
pub mod frame;
pub mod ids;
pub mod inference_window;
pub mod input_state;
pub mod journal;
pub mod jsonschema;
pub mod kinds;
pub mod ledger;
pub mod liveness;
pub mod locks;
pub mod mcp;
pub mod memory;
pub mod remote;
pub mod requirement;
pub mod patch;
pub mod pilot_ref;
pub mod policy;
pub mod port;
pub mod pressure;
pub mod py;
pub mod schemas;
pub mod settings;
pub mod states;

/// The process-local state, as when the wrapper starts (the replay of the corpus starts every scenario from it).
pub fn reset() {
    liveness::reset();
    inference_window::reset();
    continuity_store::reset();
    input_state::reset();
}
