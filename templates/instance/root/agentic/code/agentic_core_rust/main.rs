/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// The substrate mirrors the Python one whole (substrate/*.py): some of it no capacity of this wrapper calls (the Python tests do),
// some only the replay of the corpus.
#![allow(dead_code)]

mod bindings;
mod capacities;
mod continuity_create;
mod continuity_delete;
mod continuity_project;
mod continuity_stranded;
mod continuity_succeed;
mod input_answer;
mod input_request;
mod liveness_answer;
mod mailbox_ack;
mod mailbox_read;
mod mailbox_release;
mod mailbox_send;
mod pilot_activate;
mod pilot_infer;
mod pilot_launch;
mod reading_mark;
mod real;
// the capacities of the subcontext memory are served by this wrapper; their code lives in the subcontext's own tree
#[path = "../../memory/code/agentic_core_rust/memory_memorize.rs"]
mod memory_memorize;
#[path = "../../memory/code/agentic_core_rust/memory_perceive.rs"]
mod memory_perceive;
#[path = "../../memory/code/agentic_core_rust/memory_prepare.rs"]
mod memory_prepare;
#[path = "../../memory/code/agentic_core_rust/memory_read.rs"]
mod memory_read;
// the capacities of the subcontext requirement too
#[path = "../../requirement/code/agentic_core_rust/requirement_emit.rs"]
mod requirement_emit;
#[path = "../../requirement/code/agentic_core_rust/requirement_perceive.rs"]
mod requirement_perceive;
#[path = "../../requirement/code/agentic_core_rust/requirement_prepare.rs"]
mod requirement_prepare;
#[path = "../../requirement/code/agentic_core_rust/requirement_read.rs"]
mod requirement_read;
#[path = "../../requirement/code/agentic_core_rust/requirement_resolve.rs"]
mod requirement_resolve;
mod substrate;

#[cfg(test)]
mod replay;

fn main() {
    let runtime = brique_wrapper::Runtime::new();
    if let Err(err) = runtime.run(bindings::build_bindings) {
        let message = err.to_string();
        // the engine is gone: nothing to serve
        if message.contains("Connection refused") || message.contains("connection refused") {
            std::process::exit(0);
        }
        eprintln!("rust wrapper fatal error: {message}");
        std::process::exit(1);
    }
}
