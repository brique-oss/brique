/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! What decides for a continuity: a pilot_definition Matter or a Capacity that carries a plan (substrate/pilot_ref.py).

use brique_wrapper::{json, Map, Value};

use super::errors::{invalid, Res};
use super::ids::CONTEXT;
use super::memory::is_normal_path;
use super::port::Port;
use super::py;

pub const DEFAULT_MAX_INFERENCES: i64 = 100;
pub const LIMITS: &[&str] =
    &["compaction_advised_ratio", "compaction_required_ratio", "context_tokens", "max_inferences_per_message", "timeout_s", "wait_timeout_s"];
pub const DEFAULT_TIMEOUT_S: f64 = 600.0;

pub fn is_capacity(reference: &Value) -> bool {
    py::truthy(reference.get("capacity"))
}

/// The canonical absolute path of a context (no wildcard, no . or .., no double slash), or None.
pub fn context_path(value: Option<&Value>) -> Option<String> {
    let Some(Value::String(v)) = value else { return None };
    let trimmed = v.trim().trim_end_matches('/');
    let path = if trimmed.is_empty() { "/" } else { trimmed };
    (path.starts_with('/') && !path.contains('*') && is_normal_path(path)).then(|| path.to_string())
}

fn stripped(value: Option<&Value>) -> String {
    if py::truthy(value) {
        py::str_of(value.unwrap_or(&Value::Null)).trim().to_string()
    } else {
        String::new()
    }
}

/// Validate and normalize a pilot_ref. Exactly one of matter_id and capacity.
pub fn normalize(raw: Option<&Value>) -> Res<Value> {
    let Some(raw @ Value::Object(_)) = raw else { return Err(invalid("pilot_ref must be an object", Map::new())) };
    let has_matter = !stripped(raw.get("matter_id")).is_empty();
    let has_capacity = !stripped(raw.get("capacity")).is_empty();
    if has_matter == has_capacity {
        return Err(invalid(
            "pilot_ref designates exactly one of matter_id (a pilot_definition) and capacity (a Capacity pilot)",
            Map::new(),
        ));
    }
    if has_matter {
        let context = match raw.get("context") {
            None => Some(CONTEXT.to_string()),
            some => context_path(some),
        };
        let Some(context) = context else {
            return Err(invalid("pilot_ref.context must be the absolute path of the context of the pilot_definition", Map::new()));
        };
        for key in ["limits", "allowed_capacities", "forbidden_capacities", "allowed_contexts", "forbidden_contexts"] {
            if raw.get(key).is_some_and(|v| !v.is_null()) {
                return Err(invalid(format!("pilot_ref.{key} belongs to a Capacity pilot: a pilot_definition carries its own"), Map::new()));
            }
        }
        return Ok(json!({"context": context, "matter_id": py::str_of(&raw["matter_id"]).trim()}));
    }
    let context = raw.get("context");
    let capacity = py::str_of(&raw["capacity"]).trim().to_string();
    let Some(Value::String(context)) = context.filter(|c| c.as_str().is_some_and(|s| s.starts_with('/') && s.matches('/').count() >= 2))
    else {
        return Err(invalid("pilot_ref.context must be the absolute path of the Capacity context", Map::new()));
    };
    if capacity.contains('/') {
        return Err(invalid("pilot_ref.capacity is a Capacity name, without any path", Map::new()));
    }
    let mut out = Map::new();
    out.insert("context".into(), json!(context));
    out.insert("capacity".into(), json!(capacity));
    for key in ["allowed_capacities", "forbidden_capacities"] {
        match raw.get(key) {
            None | Some(Value::Null) => {}
            Some(Value::Array(listed)) if listed.iter().all(|p| p.as_str().is_some_and(|s| !s.trim().is_empty())) => {
                out.insert(key.into(), json!(listed.iter().map(|p| p.as_str().unwrap_or("").trim()).collect::<Vec<_>>()));
            }
            Some(_) => return Err(invalid(format!("pilot_ref.{key} must be a list of patterns"), Map::new())),
        }
    }
    for key in ["allowed_contexts", "forbidden_contexts"] {
        match raw.get(key) {
            None | Some(Value::Null) => {}
            Some(Value::Array(listed)) if listed.iter().all(|c| context_path(Some(c)).is_some()) => {
                out.insert(key.into(), json!(listed.iter().filter_map(|c| context_path(Some(c))).collect::<Vec<_>>()));
            }
            Some(_) => return Err(invalid(format!("pilot_ref.{key} must be a list of canonical absolute context paths"), Map::new())),
        }
    }
    match raw.get("limits") {
        None | Some(Value::Null) => {}
        Some(limits) => {
            let accepted = || invalid(format!("pilot_ref.limits accepts {}", LIMITS.join(", ")), Map::new());
            let Value::Object(limits) = limits else { return Err(accepted()) };
            if limits.keys().any(|k| !LIMITS.contains(&k.as_str())) {
                return Err(accepted());
            }
            for (key, value) in limits {
                if !value.is_number() || value.as_f64().unwrap_or(0.0) <= 0.0 {
                    return Err(invalid(format!("pilot_ref.limits.{key} must be a positive number"), Map::new()));
                }
            }
            for key in ["max_inferences_per_message", "context_tokens"] {
                if limits.get(key).is_some_and(|v| !py::is_int(Some(v))) {
                    return Err(invalid(format!("pilot_ref.limits.{key} must be an integer"), Map::new()));
                }
            }
            for key in ["compaction_advised_ratio", "compaction_required_ratio"] {
                if limits.get(key).is_some_and(|v| v.as_f64().unwrap_or(0.0) > 1.0) {
                    return Err(invalid(format!("pilot_ref.limits.{key} is a part of the window: at most 1"), Map::new()));
                }
            }
            out.insert("limits".into(), Value::Object(limits.clone()));
        }
    }
    Ok(Value::Object(out))
}

/// The referenced Matter or Capacity must exist and BE A PILOT (checked at creation and at set_pilot).
pub fn ensure_exists(port: &dyn Port, reference: &Value) -> Res<()> {
    let context = reference.get("context").and_then(Value::as_str).map(String::from);
    if is_capacity(reference) {
        let capacity = py::str_of(&reference["capacity"]);
        let answer = port.call_capacity(
            &format!("{}/read.meaning", context.clone().unwrap_or_default()),
            &json!({"input": [{"element_kind": "capacity", "element_name": capacity, "sections": ["objective"]}]}),
            "reflexive",
            None,
        );
        let answer = match answer {
            Ok(a) => a,
            Err(fault) if fault.is("NotFound") => {
                return Err(invalid("pilot_ref designates no existing Capacity", crate::details! {"pilot_ref": reference}))
            }
            Err(fault) if fault.is_agentic() => {
                return Err(invalid(format!("pilot_ref Capacity cannot be read: {}", fault.message), crate::details! {"pilot_ref": reference}))
            }
            Err(fault) => return Err(fault),
        };
        let results = py::list(answer.get("result"));
        if !results.first().is_some_and(|r| r.get("ok") == Some(&Value::Bool(true))) {
            return Err(invalid("pilot_ref designates no existing Capacity", crate::details! {"pilot_ref": reference}));
        }
        let objective = py::obj(py::obj(results[0].get("descriptor")).get("objective"));
        let declared = py::obj(objective.get("agentic")).get("pilot").cloned();
        if !matches!(declared, Some(Value::Object(_) | Value::String(_) | Value::Array(_))) {
            return Err(invalid(
                format!(
                    "pilot_ref designates the Capacity {}, which does not declare itself a pilot: an ordinary capacity is invoked, not launched. \
                     A plan of a pilot declares objective.agentic.pilot in its descriptor.",
                    py::repr_str(&capacity)
                ),
                crate::details! {"pilot_ref": reference, "missing": "objective.agentic.pilot"},
            ));
        }
    } else {
        let matter_id = py::str_of(&reference["matter_id"]);
        if !port.matter_exists(&matter_id, context.as_deref())? {
            return Err(invalid("pilot_ref designates no existing pilot_definition", crate::details! {"pilot_ref": reference}));
        }
        let kind = port.matter_objective(&matter_id, context.as_deref())?.get("type").cloned().unwrap_or(Value::Null);
        if kind.as_str() != Some("pilot_definition") {
            return Err(invalid(
                format!(
                    "pilot_ref designates the Matter {}, which is not a pilot_definition (its objective.type is {}): \
                     only a pilot_definition can be run as a pilot.",
                    py::repr_str(&matter_id),
                    py::repr_of(&kind)
                ),
                crate::details! {"pilot_ref": reference, "type": kind},
            ));
        }
    }
    Ok(())
}

pub fn max_inferences(reference: &Value) -> i64 {
    match py::obj(reference.get("limits")).get("max_inferences_per_message") {
        Some(v) if py::is_int(Some(v)) && v.as_i64().unwrap_or(0) > 0 => v.as_i64().unwrap_or(0).min(DEFAULT_MAX_INFERENCES),
        _ => DEFAULT_MAX_INFERENCES,
    }
}

pub fn timeout_s(reference: &Value) -> f64 {
    match py::obj(reference.get("limits")).get("timeout_s") {
        Some(v) if v.is_number() && v.as_f64().unwrap_or(0.0) > 0.0 => v.as_f64().unwrap_or(DEFAULT_TIMEOUT_S),
        _ => DEFAULT_TIMEOUT_S,
    }
}
