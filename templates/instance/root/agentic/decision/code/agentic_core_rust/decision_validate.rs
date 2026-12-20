/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::collections::HashSet;

use brique_wrapper::{json, Map, Value};

use crate::decision_normalize::summary_ok;
use crate::substrate::errors::{invalid, Res};
use crate::substrate::ids::new_id;
use crate::substrate::port::Port;
use crate::substrate::schemas::validate_value;
use crate::substrate::{py, remote};

pub const CAP: &str = "decision.validate";

/// Per pilot output (/root/agentic/decision/schema/pilot_output, max_count): each awaited one takes a thread of the wrapper's pool, a task in Python.
pub const MAX_INTENTIONS: usize = 32;

// <brique:capacity name="decision.validate">
// <brique:section id="#root">
pub fn run(_port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let used: HashSet<String> = py::list(params.get("used_intention_ids")).iter().map(py::str_of).collect();
    let instances: Vec<String> = py::list(params.get("instances")).iter().map(py::str_of).collect();
    let output = validate_output(&params["output"], &used, &instances)?;
    let mut payload = Map::new();
    payload.insert("output".into(), output);
    Ok(payload)
}
// </brique:capacity>

/// Complete validation before any effect. Returns the normalized output or an InvalidRequest.
pub fn validate_output(output: &Value, used: &HashSet<String>, instances: &[String]) -> Res<Value> {
    let Value::Object(out) = output else { return Err(invalid("the pilot output is not a structured object", Map::new())) };
    let mut out = out.clone();
    if out.is_empty() {
        return Err(invalid(
            "an empty pilot output is invalid: answer with at least one message to the person, for example \
             {\"messages\": [{\"to\": \"user:1\", \"kind\": \"user\", \"content\": \"<what you say>\"}]}, or with an intention, or a succession",
            Map::new(),
        ));
    }
    let mut errors: Vec<String> = Vec::new();
    let intentions = py::list(Some(&py::or(out.get("intentions"), json!([]))));
    if intentions.len() > MAX_INTENTIONS {
        errors.push(format!("at most {MAX_INTENTIONS} intentions per output, got {}: split the work over several turns", intentions.len()));
    }
    let mut by_id: Vec<(Value, Value)> = Vec::new();
    for it in intentions.iter().filter(|i| i.is_object()) {
        let id = it.get("id").cloned().unwrap_or(Value::Null);
        if by_id.iter().any(|(k, _)| *k == id) {
            errors.push(format!("duplicate intention id {}", py::repr_of(&id)));
        }
        if id.as_str().is_some_and(|i| used.contains(i)) {
            errors.push(format!("intention id {} was already used in this continuity; choose a new id", py::repr_of(&id)));
        }
        match by_id.iter_mut().find(|(k, _)| *k == id) {
            Some(entry) => entry.1 = it.clone(),
            None => by_id.push((id, it.clone())),
        }
    }
    let has = |k: &str, out: &Map<String, Value>| py::truthy(out.get(k));
    if has("projection_request", &out) && (!intentions.is_empty() || has("wait_group", &out) || has("messages", &out)) {
        errors.push("projection_request is exclusive with intentions, wait_group and messages".into());
    }
    if let Some(succession) = out.get("succession").filter(|s| !s.is_null()) {
        if !summary_ok(succession.get("summary")) {
            errors.push("succession needs a non-empty summary".into());
        }
        if !intentions.is_empty() || has("wait_group", &out) || has("messages", &out) || has("projection_request", &out) {
            errors.push("succession is exclusive with intentions, wait_group, messages and projection_request".into());
        }
    }
    if let Some(Value::Object(group)) = out.get_mut("wait_group") {
        let fresh = new_id("wg"); // Python's setdefault computes its default whatever the key holds
        group.entry("id").or_insert(json!(fresh));
        group.entry("received").or_insert(json!([]));
        group.entry("status").or_insert(json!("waiting"));
        if !py::truthy(group.get("expected")) {
            // by default a wait group waits for what the same output awaits
            let defaults: Vec<Value> = intentions
                .iter()
                .filter(|it| it.is_object() && it.get("await_response") == Some(&Value::Bool(true)))
                .map(|it| json!({"type": "intention", "ref": it["id"]}))
                .collect();
            group.insert("expected".into(), Value::Array(defaults));
        }
        let expected_len = py::list(group.get("expected")).len() as i64;
        if group.get("condition").and_then(Value::as_str) == Some("n_of_m") {
            match group.get("n") {
                Some(n) if py::is_int(Some(n)) => {
                    if n.as_i64().unwrap_or(0) > expected_len {
                        errors.push("n exceeds the number of expected items".into());
                    }
                }
                _ => errors.push("n_of_m needs an integer n".into()),
            }
        }
        if !py::truthy(group.get("expected")) {
            errors.push("a wait_group needs at least one expected item".into());
        }
        if let Some(Value::Array(items)) = group.get_mut("expected") {
            for item in items.iter_mut() {
                let Value::Object(item) = item else { continue };
                let r = item.get("ref").cloned().unwrap_or(Value::Null);
                match item.get("type").and_then(Value::as_str) {
                    Some("intention") => {
                        match by_id.iter().find(|(k, _)| *k == r) {
                            None => errors.push(format!("expected intention {} is absent from the same output", py::repr_of(&r))),
                            Some((_, target)) if target.get("await_response") != Some(&Value::Bool(true)) => {
                                errors.push(format!("expected intention {} has await_response false", py::repr_of(&r)))
                            }
                            _ => {}
                        }
                        item.entry("correlation").or_insert(json!({"intention_id": r}));
                    }
                    Some("continuity") if !py::truthy(item.get("correlation")) => {
                        item.insert("correlation".into(), json!({"continuity_id": r})); // a delegated continuity answers under its lineage id
                    }
                    _ if !py::truthy(item.get("correlation")) => errors.push(format!("expected {} needs a correlation", py::repr_of(&r))),
                    _ => {}
                }
            }
        }
    }
    for it in intentions.iter().filter(|i| i.is_object()) {
        let id = py::repr_of(it.get("id").unwrap_or(&Value::Null));
        if !it.get("await_response").is_some_and(Value::is_boolean) {
            errors.push(format!("intention {id}: await_response must be a boolean"));
        }
        let target = it.get("target_capacity").and_then(Value::as_str);
        if !target.and_then(|reference| reference.strip_prefix("/root/")).is_some_and(|path| !path.is_empty()) {
            errors.push(format!("intention {id}: target_capacity must be an absolute reference under /root/"));
        }
        if let Some(wrong) = remote::instance_error(it, instances) {
            errors.push(format!("intention {id}: {wrong}")); // a Capacity pilot (no instances): local only
        }
        let family = it.get("target_type").cloned().unwrap_or(json!("user"));
        if !family.as_str().is_some_and(|f| ["user", "matter", "reflexive", "execution", "control"].contains(&f)) {
            errors.push(format!("intention {id}: unknown target_type"));
        }
    }
    let out = Value::Object(out);
    match validate_value("pilot_output", &out) {
        Err(f) if f.is("InvalidRequest") => match f.details.get("errors") {
            Some(Value::Array(e)) => errors.extend(e.iter().map(py::str_of)),
            _ => errors.push(f.message.clone()),
        },
        other => other?,
    }
    if !errors.is_empty() {
        let shown: Vec<String> = errors.iter().take(8).cloned().collect();
        return Err(invalid(format!("invalid pilot output: {}", shown.join("; ")), crate::details! {"errors": errors}));
    }
    Ok(out)
}
