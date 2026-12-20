/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The numeric settings of the runtime, read from the environment (`BRIQUE_<NAME>`), Wrapper.md §14.1.3.
//!
//! Every setting is declared once with its default, its minimum and what an invalid value does: a strict setting stops the
//! wrapper at start, a tolerant one ignores the value and uses the default. The declarations are those of
//! vectors/settings.json, the same in every runtime.

use std::collections::BTreeMap;
use std::sync::Mutex;

/// One numeric setting.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Setting {
    pub name: String,
    pub default: i64,
    pub minimum: i64,
    pub strict: bool,
    /// What it sets, for a table; the shared file holds it for the built-in ones.
    pub what: String,
}

/// What the running process uses for one setting.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct SettingState {
    pub setting: Setting,
    pub value: i64,
    /// "default", "env", "ignored" (a value was given and could not be used) or "invalid" (the same, for a strict setting).
    pub source: &'static str,
}

const BUILT_IN: [(&str, i64, i64, bool); 15] = [
    ("BRIQUE_MAX_CONCURRENCY", 16, 1, true),
    ("BRIQUE_QUEUE_LIMIT", 256, 1, true),
    ("BRIQUE_TRANSIT_MAX_BYTES", 64 * 1024 * 1024, 1, true),
    ("BRIQUE_TRANSIT_TTL_SECONDS", 60 * 60, 1, true),
    ("BRIQUE_BUSY_ATTEMPTS", 8, 1, false),
    ("BRIQUE_BUSY_BASE_MS", 20, 0, false),
    ("BRIQUE_BUSY_CAP_MS", 1000, 0, false),
    ("BRIQUE_LEASE_TIMEOUT_MS", 30000, 1, false),
    ("BRIQUE_LEASE_RETRIES", 5, 1, false),
    ("BRIQUE_CAS_ATTEMPTS", 12, 1, false),
    ("BRIQUE_CAS_PAUSE_BASE_MS", 2, 0, false),
    ("BRIQUE_CAS_PAUSE_CAP_MS", 50, 0, false),
    ("BRIQUE_HEARTBEAT_MS", 3000, 50, false),
    ("BRIQUE_CALL_SILENCE_MS", 10000, 50, false),
    ("BRIQUE_MAX_DURATION_MS", 120000, 1000, false),
];

static DECLARED: Mutex<Vec<Setting>> = Mutex::new(Vec::new());

fn with_declared<T>(f: impl FnOnce(&mut Vec<Setting>) -> T) -> T {
    let mut declared = DECLARED.lock().unwrap_or_else(|poisoned| poisoned.into_inner());
    if declared.is_empty() {
        declared.extend(BUILT_IN.iter().map(|&(name, default, minimum, strict)| Setting {
            name: name.into(),
            default,
            minimum,
            strict,
            what: String::new(),
        }));
    }
    f(&mut declared)
}

/// The declared settings, in the order of the shared file, then those of hosted code.
pub(crate) fn declared() -> Vec<Setting> {
    with_declared(|declared| declared.clone())
}

fn find(name: &str) -> Setting {
    with_declared(|declared| declared.iter().find(|setting| setting.name == name).cloned())
        .unwrap_or_else(|| panic!("undeclared setting {name}"))
}

fn environment(name: &str) -> Option<String> {
    std::env::var(name).ok()
}

/// The value of a setting, where it comes from and, for a strict setting, an error when the value given is invalid. `lookup`
/// reads the environment.
pub(crate) fn read_setting_with(
    setting: &Setting,
    lookup: &dyn Fn(&str) -> Option<String>,
) -> (i64, &'static str, Option<String>) {
    let raw = lookup(&setting.name).unwrap_or_default();
    let raw = raw.trim();
    if raw.is_empty() {
        return (setting.default, "default", None);
    }
    if let Ok(number) = raw.parse::<i64>() {
        if number >= setting.minimum {
            return (number, "env", None);
        }
    }
    if setting.strict {
        let message = if setting.minimum == 1 {
            format!("{} must be a positive integer", setting.name)
        } else {
            format!("{} must be an integer of {} or more", setting.name, setting.minimum)
        };
        return (setting.default, "invalid", Some(message));
    }
    (setting.default, "ignored", None)
}

/// The value of a declared setting; a tolerant one never fails, a strict one with an invalid value gives its default (use
/// `strict_setting` where the wrapper must stop).
pub(crate) fn setting_int(name: &str) -> i64 {
    read_setting_with(&find(name), &environment).0
}

/// The value of a declared setting, and an error when the value given is invalid.
pub(crate) fn strict_setting(name: &str) -> Result<i64, String> {
    match read_setting_with(&find(name), &environment) {
        (_, _, Some(message)) => Err(message),
        (value, _, None) => Ok(value),
    }
}

/// Declares an integer setting of hosted code, so that it shows in `describe_settings`, in the log of the start and in the
/// diagnostic like the built-in ones, and returns its value. Declaring a name again keeps the first declaration.
pub fn declare_setting(name: &str, default: i64, minimum: i64, what: &str) -> i64 {
    with_declared(|declared| {
        if !declared.iter().any(|setting| setting.name == name) {
            declared.push(Setting { name: name.into(), default, minimum, strict: false, what: what.into() });
        }
    });
    setting_int(name)
}

/// What the running process uses for each setting, and where it comes from.
pub fn describe_settings() -> Vec<SettingState> {
    declared()
        .into_iter()
        .map(|setting| {
            let (value, source, _) = read_setting_with(&setting, &environment);
            SettingState { setting, value, source }
        })
        .collect()
}

/// The settings that are not at their default, for the log of the start and the diagnostic.
pub fn settings_not_default() -> BTreeMap<String, i64> {
    describe_settings()
        .into_iter()
        .filter(|state| state.source != "default" && state.value != state.setting.default)
        .map(|state| (state.setting.name, state.value))
        .collect()
}
