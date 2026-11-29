/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The performance settings of agentic_core (substrate/settings.py): BRIQUE_AGENTIC_<NAME> in the environment of the wrapper changes
//! the default; a value that is not a number of the type of the default, or that is below the minimum, is ignored.

pub const PREFIX: &str = "BRIQUE_AGENTIC_";

/// An integer setting, declared in the registry of the wrapper runtime (it shows in the log of the start and in the diagnostic).
pub fn int(name: &str, default: i64, minimum: i64, what: &str) -> i64 {
    brique_wrapper::declare_setting(&format!("{PREFIX}{name}"), default, minimum, what)
}

/// A setting whose default is a float.
pub fn float(name: &str, default: f64, minimum: f64, _what: &str) -> f64 {
    match std::env::var(format!("{PREFIX}{name}")) {
        Ok(raw) => match raw.trim().parse::<f64>() {
            Ok(value) if value.is_finite() && value >= minimum => value,
            _ => default,
        },
        Err(_) => default,
    }
}

use std::collections::HashMap;
use std::sync::Mutex;

/// The constants a test of the Python implementation changed (`module.NAME`): the replay of the corpus sets them for each run.
static TUNED: Mutex<Option<HashMap<String, f64>>> = Mutex::new(None);

/// The value of a constant of a module: its default, or the value the replay gives it.
pub fn tuned(key: &str, default: f64) -> f64 {
    TUNED.lock().unwrap_or_else(|e| e.into_inner()).as_ref().and_then(|m| m.get(key).copied()).unwrap_or(default)
}

pub fn tuned_int(key: &str, default: i64) -> i64 {
    tuned(key, default as f64) as i64
}

pub fn set_tuned(values: HashMap<String, f64>) {
    *TUNED.lock().unwrap_or_else(|e| e.into_inner()) = Some(values);
}
