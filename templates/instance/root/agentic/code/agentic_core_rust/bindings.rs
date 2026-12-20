/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The capacities this wrapper serves: each one its descriptor names (brique.wrapper), in /root/agentic or in its subcontexts memory and requirement.
//! agentic_core_python and agentic_core_rust each serve the capacities given to them, so that the runtime knows which calls stay in
//! this process and which go to the other wrapper. A change of mapping takes effect when the wrappers restart.

use std::path::Path;

use brique_wrapper::{BindingsFragment, Runtime, Value};

use crate::capacity_errors::typed;

use brique_wrapper::Map;

use crate::substrate::errors::Res;
use crate::substrate::port::Port;

pub type Capacity = fn(&dyn Port, &Value) -> Res<Map<String, Value>>;

/// (context relative to /root/agentic, name, run)
pub const CAPACITIES: &[(&str, &str, Capacity)] = &[
    ("runtime", crate::pilot_step::CAP, crate::pilot_step::run),
    ("cognition", crate::vocabulary_collect::CAP, crate::vocabulary_collect::run),
    ("runtime", crate::pilot_run::CAP, crate::pilot_run::run),
    ("memory", crate::memory_evocation_record::CAP, crate::memory_evocation_record::run),
    ("memory", crate::memory_evocation_perceive::CAP, crate::memory_evocation_perceive::run),
    ("cognition", crate::inference_decide::CAP, crate::inference_decide::run),
    ("cognition", crate::request_compose::CAP, crate::request_compose::run),
    ("decision", crate::decision_apply::CAP, crate::decision_apply::run),
    ("runtime", crate::control_drain::CAP, crate::control_drain::run),
    ("continuity", crate::continuity_remove_owned::CAP, crate::continuity_remove_owned::run),
    ("continuity", crate::continuity_unlink::CAP, crate::continuity_unlink::run),
    ("mailbox", crate::mailbox_wake::CAP, crate::mailbox_wake::run),
    ("mailbox", crate::mailbox_route::CAP, crate::mailbox_route::run),
    ("continuity", crate::continuity_materialize::CAP, crate::continuity_materialize::run),
    ("continuity", crate::projection_select::CAP, crate::projection_select::run),
    ("requirement", crate::requirement_document_compose::CAP, crate::requirement_document_compose::run),
    ("requirement", crate::requirement_candidate_validate::CAP, crate::requirement_candidate_validate::run),
    ("memory", crate::memory_document_compose::CAP, crate::memory_document_compose::run),
    ("memory", crate::memory_candidate_validate::CAP, crate::memory_candidate_validate::run),
    ("continuity", crate::continuity_create::CAP, crate::continuity_create::run),
    ("continuity", crate::continuity_delete::CAP, crate::continuity_delete::run),
    ("continuity", crate::continuity_project::CAP, crate::continuity_project::run),
    ("continuity", crate::continuity_stranded::CAP, crate::continuity_stranded::run),
    ("continuity", crate::continuity_succeed::CAP, crate::continuity_succeed::run),
    ("input", crate::input_answer::CAP, crate::input_answer::run),
    ("input", crate::input_request::CAP, crate::input_request::run),
    // each wrapper answers for its own runs under a name of its own: the other one asks it before taking a continuity over
    ("runtime", "liveness.agentic_core_python", crate::liveness_answer::run),
    ("runtime", "liveness.agentic_core_rust", crate::liveness_answer::run),
    ("mailbox", crate::mailbox_ack::CAP, crate::mailbox_ack::run),
    ("mailbox", crate::mailbox_read::CAP, crate::mailbox_read::run),
    ("mailbox", crate::mailbox_release::CAP, crate::mailbox_release::run),
    ("mailbox", crate::mailbox_send::CAP, crate::mailbox_send::run),
    ("runtime", crate::pilot_activate::CAP, crate::pilot_activate::run),
    ("cognition", crate::pilot_infer::CAP, crate::pilot_infer::run),
    ("runtime", crate::pilot_launch::CAP, crate::pilot_launch::run),
    ("continuity", crate::reading_mark::CAP, crate::reading_mark::run),
    ("memory", crate::memory_memorize::CAP, crate::memory_memorize::run),
    ("memory", crate::memory_perceive::CAP, crate::memory_perceive::run),
    ("memory", crate::memory_prepare::CAP, crate::memory_prepare::run),
    ("memory", crate::memory_read::CAP, crate::memory_read::run),
    ("requirement", crate::requirement_emit::CAP, crate::requirement_emit::run),
    ("requirement", crate::requirement_perceive::CAP, crate::requirement_perceive::run),
    ("requirement", crate::requirement_prepare::CAP, crate::requirement_prepare::run),
    ("requirement", crate::requirement_read::CAP, crate::requirement_read::run),
    ("requirement", crate::requirement_resolve::CAP, crate::requirement_resolve::run),
    ("prompt", crate::prompt_compose::CAP, crate::prompt_compose::run),
    ("decision", crate::decision_normalize::CAP, crate::decision_normalize::run),
    ("decision", crate::decision_validate::CAP, crate::decision_validate::run),
];

/// The directory of /root/agentic, where the descriptors of the capacities are: <ctx_dir> when the wrapper runs from its build
/// directory, else found from this source tree.
fn agentic_dir(runtime: &Runtime) -> std::path::PathBuf {
    let from_runtime = runtime.ctx_dir().to_path_buf();
    if from_runtime.join("capacity").is_dir() {
        return from_runtime;
    }
    Path::new(env!("CARGO_MANIFEST_DIR")).join("../..")
}

/// A capacity is bound in the wrapper its descriptor names.
fn served_here(agentic: &Path, context: &str, name: &str, wrapper: &str) -> bool {
    let path = agentic.join(context).join("capacity").join(format!("{name}.json"));
    let Ok(text) = std::fs::read_to_string(path) else { return false };
    let Ok(descriptor) = serde_json::from_str::<Value>(&text) else { return false };
    wrapper.is_empty() || descriptor.get("brique").and_then(|b| b.get("wrapper")).and_then(Value::as_str) == Some(wrapper)
}

pub fn build_bindings(runtime: &Runtime) -> BindingsFragment {
    let agentic = agentic_dir(runtime);
    let wrapper = runtime.wrapper_name().to_string();
    let mut fragment = BindingsFragment::new();
    for (context, name, capacity) in CAPACITIES {
        if served_here(&agentic, context, name, &wrapper) {
            fragment = fragment.capacity(*context, *name, typed(context, name, *capacity));
        }
    }
    fragment
}
