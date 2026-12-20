/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Whose authority the work of agentic_core runs with when agentic_core called itself (substrate/authority.py). A call whose origin is
//! this context and one of the capacities agentic_core binds was emitted by agentic_core: the work it starts carries agentic_core's own
//! authority, not the delegation of that request (a run outlives the bounds of a delegation). A call from anyone else keeps its own.

use super::memory::CONTEXT as MEMORY_CONTEXT;

/// The capacities agentic_core binds (bindings.rs).
pub const OWN_CAPACITIES: &[(&str, &[&str])] = &[
    ("/root/agentic/continuity", &["continuity.create", "continuity.delete", "continuity.unlink", "continuity.remove_owned", "continuity.project", "continuity.materialize", "projection.select", "continuity.succeed", "continuity.stranded", "reading.mark"]),
    ("/root/agentic/input", &["input.answer", "input.request"]),
    ("/root/agentic/mailbox", &["mailbox.send", "mailbox.route", "mailbox.wake", "mailbox.read", "mailbox.ack", "mailbox.release"]),
    ("/root/agentic/runtime", &["pilot.activate", "pilot.run", "pilot.step", "control.drain", "pilot.launch"]),
    ("/root/agentic/cognition", &["pilot.infer", "request.compose", "inference.decide", "vocabulary.collect"]),
];
/// The capacities of the subcontext memory, served by the same wrappers.
pub const OWN_MEMORY_CAPACITIES: &[&str] = &["memory.memorize", "memory.candidate.validate", "memory.document.compose", "memory.evocation.perceive", "memory.evocation.record", "memory.perceive", "memory.prepare", "memory.read"];

/// Was the capacity being served called by agentic_core itself? The origin is (context, capacity) of the caller.
pub fn served_for_itself(origin: Option<(&str, &str)>) -> bool {
    match origin {
        Some((context, cap)) => OWN_CAPACITIES.iter().any(|(ctx, caps)| *ctx == context && caps.contains(&cap)) || (context == MEMORY_CONTEXT && OWN_MEMORY_CAPACITIES.contains(&cap)),
        None => false,
    }
}
