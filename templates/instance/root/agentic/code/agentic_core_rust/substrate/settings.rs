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
