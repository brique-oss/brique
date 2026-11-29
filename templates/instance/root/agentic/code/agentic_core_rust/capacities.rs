/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The capacities this implementation knows, by name: what the bindings serve and what the conformance replay runs.

use brique_wrapper::{Map, Value};

use crate::substrate::errors::Res;
use crate::substrate::port::Port;

pub type Capacity = fn(&dyn Port, &Value) -> Res<Map<String, Value>>;

/// (context relative to /root/agentic, name, run)
pub const CAPACITIES: &[(&str, &str, Capacity)] = &[
    ("", crate::continuity_create::CAP, crate::continuity_create::run),
    ("", crate::continuity_delete::CAP, crate::continuity_delete::run),
    ("", crate::continuity_project::CAP, crate::continuity_project::run),
    ("", crate::continuity_stranded::CAP, crate::continuity_stranded::run),
    ("", crate::continuity_succeed::CAP, crate::continuity_succeed::run),
    ("", crate::input_answer::CAP, crate::input_answer::run),
    ("", crate::input_request::CAP, crate::input_request::run),
    // each wrapper answers for its own runs under a name of its own: the other one asks it before taking a continuity over
    ("", "liveness.agentic_core_python", crate::liveness_answer::run),
    ("", "liveness.agentic_core_rust", crate::liveness_answer::run),
    ("", crate::mailbox_ack::CAP, crate::mailbox_ack::run),
    ("", crate::mailbox_read::CAP, crate::mailbox_read::run),
    ("", crate::mailbox_release::CAP, crate::mailbox_release::run),
    ("", crate::mailbox_send::CAP, crate::mailbox_send::run),
    ("", crate::pilot_activate::CAP, crate::pilot_activate::run),
    ("", crate::pilot_infer::CAP, crate::pilot_infer::run),
    ("", crate::pilot_launch::CAP, crate::pilot_launch::run),
    ("", crate::reading_mark::CAP, crate::reading_mark::run),
    ("memory", crate::memory_memorize::CAP, crate::memory_memorize::run),
    ("memory", crate::memory_perceive::CAP, crate::memory_perceive::run),
    ("memory", crate::memory_prepare::CAP, crate::memory_prepare::run),
    ("memory", crate::memory_read::CAP, crate::memory_read::run),
    ("requirement", crate::requirement_emit::CAP, crate::requirement_emit::run),
    ("requirement", crate::requirement_perceive::CAP, crate::requirement_perceive::run),
    ("requirement", crate::requirement_prepare::CAP, crate::requirement_prepare::run),
    ("requirement", crate::requirement_read::CAP, crate::requirement_read::run),
    ("requirement", crate::requirement_resolve::CAP, crate::requirement_resolve::run),
];

pub fn find(name: &str) -> Option<Capacity> {
    CAPACITIES.iter().find(|(_, n, _)| *n == name).map(|(_, _, run)| *run)
}
