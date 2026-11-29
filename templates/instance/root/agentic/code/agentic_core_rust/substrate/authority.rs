/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Whose authority the work of agentic_core runs with when agentic_core called itself (substrate/authority.py). A call whose origin is
//! this context and one of the capacities agentic_core binds was emitted by agentic_core: the work it starts carries agentic_core's own
//! authority, not the delegation of that request (a run outlives the bounds of a delegation). A call from anyone else keeps its own.

use super::ids::CONTEXT;
use super::memory::CONTEXT as MEMORY_CONTEXT;

/// The capacities agentic_core binds (bindings.rs).
pub const OWN_CAPACITIES: &[&str] = &[
    "continuity.create", "continuity.delete", "continuity.project", "continuity.succeed", "continuity.stranded", "input.answer",
    "input.request", "mailbox.send", "mailbox.read", "mailbox.ack", "mailbox.release", "pilot.activate", "pilot.infer", "pilot.launch",
    "reading.mark",
];
/// The capacities of the subcontext memory, served by the same wrappers.
pub const OWN_MEMORY_CAPACITIES: &[&str] = &["memory.memorize", "memory.perceive", "memory.prepare", "memory.read"];

/// Was the capacity being served called by agentic_core itself? The origin is (context, capacity) of the caller.
pub fn served_for_itself(origin: Option<(&str, &str)>) -> bool {
    match origin {
        Some((context, cap)) => (context == CONTEXT && OWN_CAPACITIES.contains(&cap)) || (context == MEMORY_CONTEXT && OWN_MEMORY_CAPACITIES.contains(&cap)),
        None => false,
    }
}
