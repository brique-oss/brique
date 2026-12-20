/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// The substrate mirrors the Python one (substrate/*.py). An item no capacity of this wrapper calls says so on itself: kept as a
// mirror (`allow(dead_code)`), or used by the unit tests (`cfg_attr(not(test), ...)`).

mod bindings;
mod capacity_errors;
#[path = "../../continuity/code/agentic_core_rust/continuity_remove_owned.rs"]
mod continuity_remove_owned;
#[path = "../../continuity/code/agentic_core_rust/continuity_unlink.rs"]
mod continuity_unlink;
#[path = "../../continuity/code/agentic_core_rust/continuity_materialize.rs"]
mod continuity_materialize;
#[path = "../../continuity/code/agentic_core_rust/projection_select.rs"]
mod projection_select;
#[path = "../../continuity/code/agentic_core_rust/continuity_create.rs"]
mod continuity_create;
#[path = "../../continuity/code/agentic_core_rust/continuity_delete.rs"]
mod continuity_delete;
#[path = "../../continuity/code/agentic_core_rust/continuity_project.rs"]
mod continuity_project;
#[path = "../../continuity/code/agentic_core_rust/continuity_stranded.rs"]
mod continuity_stranded;
#[path = "../../continuity/code/agentic_core_rust/continuity_succeed.rs"]
mod continuity_succeed;
#[path = "../../input/code/agentic_core_rust/input_answer.rs"]
mod input_answer;
#[path = "../../input/code/agentic_core_rust/input_request.rs"]
mod input_request;
#[path = "../../runtime/code/agentic_core_rust/pilot_step.rs"]
mod pilot_step;
#[path = "../../runtime/code/agentic_core_rust/pilot_run.rs"]
mod pilot_run;
#[path = "../../runtime/code/agentic_core_rust/control_drain.rs"]
mod control_drain;
#[path = "../../runtime/code/agentic_core_rust/liveness_answer.rs"]
mod liveness_answer;
#[path = "../../mailbox/code/agentic_core_rust/mailbox_wake.rs"]
mod mailbox_wake;
#[path = "../../mailbox/code/agentic_core_rust/mailbox_route.rs"]
mod mailbox_route;
#[path = "../../mailbox/code/agentic_core_rust/mailbox_ack.rs"]
mod mailbox_ack;
#[path = "../../mailbox/code/agentic_core_rust/mailbox_read.rs"]
mod mailbox_read;
#[path = "../../mailbox/code/agentic_core_rust/mailbox_release.rs"]
mod mailbox_release;
#[path = "../../mailbox/code/agentic_core_rust/mailbox_send.rs"]
mod mailbox_send;
#[path = "../../runtime/code/agentic_core_rust/pilot_activate.rs"]
mod pilot_activate;
#[path = "../../cognition/code/agentic_core_rust/vocabulary_collect.rs"]
mod vocabulary_collect;
#[path = "../../cognition/code/agentic_core_rust/inference_decide.rs"]
mod inference_decide;
#[path = "../../cognition/code/agentic_core_rust/request_compose.rs"]
mod request_compose;
#[path = "../../cognition/code/agentic_core_rust/pilot_infer.rs"]
mod pilot_infer;
#[path = "../../runtime/code/agentic_core_rust/pilot_launch.rs"]
mod pilot_launch;
#[path = "../../continuity/code/agentic_core_rust/reading_mark.rs"]
mod reading_mark;
mod real;
// the capacities of the subcontext memory are served by this wrapper; their code lives in the subcontext's own tree
#[path = "../../memory/code/agentic_core_rust/memory_evocation_record.rs"]
mod memory_evocation_record;
#[path = "../../memory/code/agentic_core_rust/memory_evocation_perceive.rs"]
mod memory_evocation_perceive;
#[path = "../../memory/code/agentic_core_rust/memory_document_compose.rs"]
mod memory_document_compose;
#[path = "../../memory/code/agentic_core_rust/memory_candidate_validate.rs"]
mod memory_candidate_validate;
#[path = "../../memory/code/agentic_core_rust/memory_memorize.rs"]
mod memory_memorize;
#[path = "../../memory/code/agentic_core_rust/memory_perceive.rs"]
mod memory_perceive;
#[path = "../../memory/code/agentic_core_rust/memory_prepare.rs"]
mod memory_prepare;
#[path = "../../memory/code/agentic_core_rust/memory_read.rs"]
mod memory_read;
// the capacities of the subcontext requirement too
#[path = "../../requirement/code/agentic_core_rust/requirement_document_compose.rs"]
mod requirement_document_compose;
#[path = "../../requirement/code/agentic_core_rust/requirement_candidate_validate.rs"]
mod requirement_candidate_validate;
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
#[path = "../../prompt/code/agentic_core_rust/prompt_compose.rs"]
mod prompt_compose;
#[path = "../../decision/code/agentic_core_rust/decision_apply.rs"]
mod decision_apply;
#[path = "../../decision/code/agentic_core_rust/decision_normalize.rs"]
mod decision_normalize;
#[path = "../../decision/code/agentic_core_rust/decision_validate.rs"]
mod decision_validate;
mod substrate;

fn main() {
    let runtime = brique_wrapper::Runtime::new();
    if let Err(err) = runtime.run(bindings::build_bindings) {
        let message = err.to_string();
        // the engine is gone: nothing to serve
        if brique_wrapper::is_connection_refused(&err) {
            std::process::exit(0);
        }
        eprintln!("rust wrapper fatal error: {message}");
        std::process::exit(1);
    }
}
