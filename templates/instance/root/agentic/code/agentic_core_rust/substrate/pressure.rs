/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Compaction pressure (substrate/pressure.py): how full the model context is, in tokens (never in bytes).

use brique_wrapper::{json, Value};

pub const DEFAULT_ADVISED_RATIO: f64 = 0.60;
pub const DEFAULT_REQUIRED_RATIO: f64 = 0.85;
pub const CHARS_PER_TOKEN: usize = 4;

/// Coarse estimation used before the provider has reported a real measure.
pub fn estimate_tokens(value: &Value) -> i64 {
    let text = super::py::dumps(value, super::py::Dumps { sort_keys: false, ensure_ascii: false, compact: false });
    std::cmp::max(1, (super::py::len(&text) / CHARS_PER_TOKEN) as i64)
}

fn limits(pilot: &Value) -> Value {
    Value::Object(super::py::obj(pilot.get("limits")))
}

pub fn window(pilot: &Value) -> Option<i64> {
    match limits(pilot).get("context_tokens") {
        Some(Value::Number(n)) if n.is_i64() && n.as_i64().unwrap_or(0) > 0 => n.as_i64(),
        _ => None,
    }
}

fn ratio(pilot: &Value, key: &str, default: f64) -> f64 {
    match limits(pilot).get(key) {
        Some(Value::Number(n)) => {
            let f = n.as_f64().unwrap_or(0.0);
            if 0.0 < f && f <= 1.0 {
                f
            } else {
                default
            }
        }
        _ => default,
    }
}

/// Python's round(x, 3): the exact decimal value of x rounded half to even, which is how Rust formats a float with a precision.
pub fn round3(x: f64) -> f64 {
    format!("{x:.3}").parse::<f64>().unwrap_or(x)
}

/// None when no window is declared or nothing was measured; else the level of the context pressure.
pub fn pressure(pilot: &Value, tokens: Option<i64>) -> Option<Value> {
    let size = window(pilot)?;
    let tokens = tokens?;
    let advised = ratio(pilot, "compaction_advised_ratio", DEFAULT_ADVISED_RATIO);
    let required = ratio(pilot, "compaction_required_ratio", DEFAULT_REQUIRED_RATIO).max(advised);
    let r = tokens as f64 / size as f64;
    let level = if r >= required {
        "required"
    } else if r >= advised {
        "advised"
    } else {
        "none"
    };
    Some(json!({"tokens": tokens, "window": size, "ratio": round3(r), "level": level}))
}
