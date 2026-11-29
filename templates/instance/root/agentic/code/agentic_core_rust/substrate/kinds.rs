/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Kinds of journal lines (substrate/kinds.py): the characterization that tells the thread of the LLM from the follow-up of the
//! machinery. The kind is set by the tool that writes the line; the LLM never sets it.

/// The thread of the LLM: kept by default in the continuity.
pub const THREAD_KINDS: &[&str] =
    &["framework", "user", "pilot", "capacity_intention", "capacity_response", "memory_evocation", "continuity", "summary", "prompt", "completion"];
/// The follow-up of the machinery: kept in the journal, outside the continuity by default.
pub const FOLLOW_UP_KINDS: &[&str] = &["event", "projection", "error", "control"];
/// Written only by agentic_core: never accepted from outside, never reach a mailbox.
pub const HISTORY_ONLY_KINDS: &[&str] = &["framework", "summary", "prompt", "completion", "memory_evocation", "event", "projection", "error"];
/// The cognitive frame of the continuity: never dropped, never compacted.
pub const PINNED_KINDS: &[&str] = &["framework"];
/// Lines of the effects of a decision, left out of the conversation of a pilot_definition.
pub const EFFECT_KINDS: &[&str] = &["pilot", "capacity_intention"];
/// Lines a budget never drops (but counts).
pub const BUDGET_PROTECTED_KINDS: &[&str] = &["summary"];
/// Lines whose full content the in-memory continuity keeps: the thread, and the control stimuli.
pub const RETAINED_KINDS: &[&str] = &[
    "framework", "user", "pilot", "capacity_intention", "capacity_response", "memory_evocation", "continuity", "summary", "prompt", "completion",
    "control",
];

pub fn has(kinds: &[&str], kind: Option<&str>) -> bool {
    kind.is_some_and(|k| kinds.contains(&k))
}
