/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The family of a capacity, when the code knows it for certain: what the pilot_definition declares, else what the name of an engine
//! capacity says (substrate/families.py).

use brique_wrapper::{Map, Value};

/// The capacities every context has: their names say their family.
pub const ENGINE_FAMILIES: &[(&str, &[&str])] = &[
    ("reflexive", &["read.", "meaning.", "vocabulary.", "edit.", "trace."]),
    ("matter", &["matter.", "structure."]),
    ("execution", &["wrapper."]),
    ("control", &["context.start", "context.restart", "context.stop"]),
];

pub fn family_of(reference: &str, known: &Map<String, Value>) -> Option<String> {
    if let Some(found) = known.get(reference) {
        return Some(super::py::str_of(found));
    }
    let base = reference.rsplit('/').next().unwrap_or(reference);
    ENGINE_FAMILIES.iter().find(|(_, prefixes)| prefixes.iter().any(|p| base.starts_with(p))).map(|(family, _)| family.to_string())
}
