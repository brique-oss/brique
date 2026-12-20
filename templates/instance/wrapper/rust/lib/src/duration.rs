/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! A capacity bounds its own run (Wrapper.md §9.1, "Maximum duration of a capacity"): past its maximum duration the caller is
//! answered `timeout` at once, a `running` of the call is not sent any more, and the result the hosted code returns later is
//! dropped. The bound is the one its descriptor declares (`brique.max_duration_s`), passed by the engine in
//! `BRIQUE_CAPACITY_MAX_DURATION_MS`, or `BRIQUE_MAX_DURATION_MS`.

use std::collections::HashMap;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Mutex;
use std::time::Duration;

use serde_json::Value;

use crate::registry::normalize_context;
use crate::settings;

/// Reads `BRIQUE_CAPACITY_MAX_DURATION_MS`: capacity key -> milliseconds. An invalid value or entry is ignored, like a tolerant
/// setting: the capacity then runs with `BRIQUE_MAX_DURATION_MS`.
pub(crate) fn capacity_durations(raw: &str) -> HashMap<String, Duration> {
    let mut out = HashMap::new();
    if let Ok(Value::Object(values)) = serde_json::from_str::<Value>(raw) {
        for (key, value) in values {
            if let Some(ms) = value.as_i64().filter(|ms| *ms > 0) {
                out.insert(key, Duration::from_millis(ms as u64));
            }
        }
    }
    out
}

/// The key of a capacity in `BRIQUE_CAPACITY_MAX_DURATION_MS`: its name, prefixed by its rel_ctx and a `/` when it has one.
pub(crate) fn capacity_key(context: &str, name: &str) -> String {
    let context = normalize_context(context);
    if context.is_empty() {
        name.to_string()
    } else {
        format!("{context}/{name}")
    }
}

static DURATIONS: Mutex<Option<HashMap<String, Duration>>> = Mutex::new(None);

/// The longest run of one capacity.
pub(crate) fn max_duration(context: &str, name: &str) -> Duration {
    let mut durations = DURATIONS.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
    durations
        .get_or_insert_with(|| capacity_durations(&std::env::var("BRIQUE_CAPACITY_MAX_DURATION_MS").unwrap_or_default()))
        .get(&capacity_key(context, name))
        .copied()
        .unwrap_or_else(|| Duration::from_millis(settings::setting_int("BRIQUE_MAX_DURATION_MS").max(1) as u64))
}

/// Sets the bounds the engine would pass, for the tests of one process.
#[cfg(test)]
pub(crate) fn set_durations(raw: &str) {
    *DURATIONS.lock().unwrap_or_else(|poisoned| poisoned.into_inner()) = Some(capacity_durations(raw));
}

/// How long an awaited call may hear nothing (no answer and no `running`) before it is given up (`BRIQUE_CALL_SILENCE_MS`).
pub(crate) fn call_silence() -> Duration {
    Duration::from_millis(settings::setting_int("BRIQUE_CALL_SILENCE_MS").max(1) as u64)
}

/// One capacity call: exactly one final answer leaves for it.
#[derive(Default)]
pub(crate) struct CallState {
    answered: AtomicBool,
}

impl CallState {
    /// Reserves the final answer of the call; it is true once only.
    pub(crate) fn claim(&self) -> bool {
        self.answered.compare_exchange(false, true, Ordering::AcqRel, Ordering::Acquire).is_ok()
    }

    /// The final answer of the call has left: a `running` must not follow it.
    pub(crate) fn over(&self) -> bool {
        self.answered.load(Ordering::Acquire)
    }
}
