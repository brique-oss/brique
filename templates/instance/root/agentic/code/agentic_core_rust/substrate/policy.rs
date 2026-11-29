/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The policy of a pilot (substrate/policy.py): which capacities its intentions may address. It is code, applied before any effect.

use brique_wrapper::Value;

use super::memory::is_normal_path;
use super::py;

/// agentic_core exposes these two to every pilot: it allows them too.
pub const READERS: &[&str] = &["/root/read.capacity", "*/read.meaning"];
pub const MEMORY_CAPACITIES: &[&str] = &[
    "/root/agentic/memory/memory.prepare",
    "/root/agentic/memory/memory.memorize",
    "/root/agentic/memory/memory.perceive",
    "/root/agentic/memory/memory.read",
];

/// A pattern where * stands for any text, / included, against the whole reference.
pub fn matches(pattern: &str, reference: &str) -> bool {
    let parts: Vec<&str> = pattern.split('*').collect();
    if parts.len() == 1 {
        return pattern == reference;
    }
    let (first, last) = (parts[0], parts[parts.len() - 1]);
    if !reference.starts_with(first) || reference.len() < first.len() + last.len() || !reference.ends_with(last) {
        return false;
    }
    let mut rest = &reference[first.len()..reference.len() - last.len()];
    for part in &parts[1..parts.len() - 1] {
        match rest.find(part) {
            Some(i) => rest = &rest[i + part.len()..],
            None => return false,
        }
    }
    true
}

pub fn patterns(value: Option<&Value>) -> Vec<String> {
    py::list(value).iter().filter_map(|p| p.as_str().filter(|s| !s.is_empty()).map(String::from)).collect()
}

pub fn context_of(reference: &str) -> &str {
    reference.rsplit_once('/').map(|(c, _)| c).unwrap_or("")
}

/// The capacity is addressed to this context or to a context nested in it.
pub fn in_context(reference: &str, context: &str) -> bool {
    let (where_, base) = (context_of(reference), context.trim_end_matches('/'));
    where_ == base || where_.starts_with(&format!("{base}/"))
}

pub struct Policy {
    pub allowed: Vec<String>,
    pub forbidden: Vec<String>,
    pub allowed_contexts: Vec<String>,
    pub forbidden_contexts: Vec<String>,
}

/// The policy of what decides: the pilot_ref of a Capacity pilot, the pilot_definition otherwise.
pub fn policy_of(pilot: &Value, capacity_ref: Option<&Value>) -> Policy {
    let source = capacity_ref.unwrap_or(pilot);
    let mut allowed = patterns(source.get("allowed_capacities"));
    if !allowed.is_empty() && capacity_ref.is_none() && pilot.get("memory").is_some_and(Value::is_object) {
        for r in MEMORY_CAPACITIES {
            if !allowed.iter().any(|a| a == r) {
                allowed.push(r.to_string());
            }
        }
    }
    Policy {
        allowed,
        forbidden: patterns(source.get("forbidden_capacities")),
        allowed_contexts: patterns(source.get("allowed_contexts")),
        forbidden_contexts: patterns(source.get("forbidden_contexts")),
    }
}

/// Why the pilot may not invoke this reference, or None when it may.
pub fn refusal(policy: &Policy, reference: &Value) -> Option<String> {
    let Some(reference) = reference.as_str().filter(|r| r.starts_with('/') && is_normal_path(r)) else {
        return Some("the target is not a canonical absolute reference".into());
    };
    for pattern in &policy.forbidden {
        if matches(pattern, reference) {
            return Some(format!("forbidden by the pilot policy ({pattern})"));
        }
    }
    for context in &policy.forbidden_contexts {
        if in_context(reference, context) {
            return Some(format!("forbidden by the pilot policy (context {context})"));
        }
    }
    if (!policy.allowed.is_empty() || !policy.allowed_contexts.is_empty())
        && !(policy.allowed.iter().map(String::as_str).chain(READERS.iter().copied()).any(|p| matches(p, reference))
            || policy.allowed_contexts.iter().any(|c| in_context(reference, c)))
    {
        return Some("not among the capacities or contexts this pilot may use".into());
    }
    None
}

/// Why the pilot may not write in this Context, or None when it may.
pub fn context_refusal(path: &Value, allowed_contexts: &[String], forbidden_contexts: &[String]) -> Option<String> {
    let Some(path) = path.as_str().filter(|p| p.starts_with('/') && is_normal_path(p)) else {
        return Some("the context is not a canonical absolute path".into());
    };
    let inside = |base: &str| {
        let base = base.trim_end_matches('/');
        path == base || path.starts_with(&format!("{base}/"))
    };
    for context in forbidden_contexts {
        if inside(context) {
            return Some(format!("forbidden by the pilot policy (context {context})"));
        }
    }
    if !allowed_contexts.is_empty() && !allowed_contexts.iter().any(|c| inside(c)) {
        return Some("not among the contexts this pilot may use".into());
    }
    None
}
