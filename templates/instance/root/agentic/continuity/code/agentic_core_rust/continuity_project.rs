/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! continuity.project: a deterministic, non-cognitive view of a continuity (code/agentic_core_python/continuity_project.py). It only
//! reads. The source is the in-memory continuity: by default the whole thread of the LLM.

use std::collections::{HashMap, HashSet};

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::continuity_store::{self, lock, Continuity};
use crate::substrate::errors::{invalid, not_found, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids};
use crate::substrate::jsonschema::py_eq;
use crate::substrate::kinds::{has, PINNED_KINDS};
use crate::substrate::port::Port;
use crate::substrate::py;
use crate::substrate::schemas::validate_value;

pub const CAP: &str = "continuity.project";
const LIST_KEYS: &[&str] = &["include_kinds", "exclude_kinds", "message_ids", "continuity_ids"];

fn kind_of(m: &Value) -> Option<&str> {
    m.get("kind").and_then(Value::as_str)
}

// <brique:import name="/root/agentic/continuity/projection.select" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="continuity.project">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    // <brique:section id="#resolve_definition">
    let requested = py::or(params.get("projection"), json!({}));
    // <brique:section id="#default_mode">
    let mode = py::or(params.get("mode"), json!("merge"));
    if !matches!(mode.as_str(), Some("merge" | "replace")) {
        return Err(invalid("mode must be merge or replace", Map::new()));
    }
    validate_value("projection_definition", &requested)?;
    let default = params.get("default_projection").cloned().unwrap_or(Value::Null);
    if !default.is_null() {
        validate_value("projection_definition", &default)?;
    }
    let budget = match params.as_object().and_then(|p| p.get("budget")) {
        Some(b) => b.clone(),
        None => requested.get("budget").cloned().unwrap_or(Value::Null),
    };
    if !budget.is_null() && !(py::is_int(Some(&budget)) && budget.as_i64().unwrap_or(0) > 0) {
        return Err(invalid("budget must be a positive integer (maximum size of the selected messages, in characters)", Map::new()));
    }
    // <brique:section id="#resolve_state">
    let ids = matter_ids(&cid)?;
    let definition = if mode == "merge" {
        // <brique:section id="#merge">
        merge_definitions(&if py::truthy(Some(&default)) { default.clone() } else { json!({}) }, &requested)
    } else {
        // <brique:section id="#replace">
        requested.clone()
    };
    // the contract resolves both together: both are asked for, whatever the other answers
    let header = port.matter_read(&ids.continuity, None);
    let journal = continuity_store::get(port, &cid);
    let (header, journal) = match (header, journal) {
        (Ok(h), Ok(j)) => (h, j),
        (Err(f), _) | (_, Err(f)) if f.is("NotFound") => {
            return Err(not_found("the continuity does not exist", crate::details! {"continuity_id": cid}));
        }
        (Err(f), _) | (_, Err(f)) => return Err(f),
    };
    let continuity = header.content;
    // --- optional explicit inter-continuity composition -----------------------------------
    // <brique:section id="#collect_sources">
    let mut related_ids: Vec<Value> = Vec::new();
    if py::truthy(definition.get("include_parent")) && py::truthy(continuity.get("parent_id")) {
        related_ids.push(continuity["parent_id"].clone());
    }
    if py::truthy(definition.get("include_children")) {
        related_ids.extend(py::list(continuity.get("children")));
    }
    related_ids.extend(py::list(definition.get("continuity_ids")));
    let mut seen = HashSet::new();
    let related_ids: Vec<String> =
        related_ids.iter().map(py::str_of).filter(|r| seen.insert(r.clone())).filter(|r| *r != cid).collect();
    let snapshot: Continuity = lock(&journal).clone();
    let mut sizes: HashMap<String, usize> = snapshot.sizes.clone();
    // <brique:section id="#local">
    let mut groups = vec![(cid.clone(), source(port, &cid, &snapshot, &definition)?)];
    // <brique:section id="#related">
    for related_id in &related_ids {
        let other = match continuity_store::get(port, related_id) {
            Err(f) if f.is("NotFound") => {
                return Err(not_found("an explicitly referenced continuity does not exist", crate::details! {"continuity_id": related_id}));
            }
            other => other?,
        };
        let other = lock(&other).clone();
        groups.push((related_id.clone(), source(port, related_id, &other, &definition)?));
        for (k, v) in &other.sizes {
            sizes.insert(format!("{related_id}\u{0}{k}"), *v);
        }
    }
    // the pinned lines (the cognitive frame) are set aside: no filter, limit or budget touches them; they come back first
    let pinned: Vec<Value> = snapshot.thread().iter().filter(|m| has(PINNED_KINDS, kind_of(m))).cloned().collect();
    let effective_budget = if budget.is_null() { definition.get("budget").cloned().unwrap_or(Value::Null) } else { budget };
    let selection = port.call("/root/agentic/continuity/projection.select", &json!({"continuity_id": cid, "sources": groups, "effective_projection": definition, "budget": effective_budget, "sizes": sizes}))?;
    let selected: Vec<(String, Vec<Value>)> = serde_json::from_value(selection["messages"].clone()).map_err(|_| invalid("invalid projected messages", Map::new()))?;
    let omitted = selection["omitted_count"].clone();
    let selected: Vec<(String, Vec<Value>)> =
        selected.into_iter().map(|(g, msgs)| if g == cid { (g, pinned.iter().cloned().chain(msgs).collect()) } else { (g, msgs) }).collect();
    // <brique:section id="#materialize_view">
    let own: Vec<Value> = selected.iter().filter(|(g, _)| *g == cid).flat_map(|(_, m)| m.clone()).collect();
    let related: Vec<Value> =
        selected.iter().filter(|(g, _)| *g != cid).map(|(g, msgs)| json!({"continuity_id": g, "messages": msgs})).collect();
    let mut view = obj(json!({"definition": definition, "messages": own}));
    if !related.is_empty() {
        view.insert("related".into(), Value::Array(related));
    }
    let selected_ids: Vec<Value> = selected.iter().flat_map(|(_, msgs)| msgs.iter().map(|m| m["id"].clone())).collect();
    Ok(obj(json!({"continuity_id": cid, "projection": view, "selected_message_ids": selected_ids, "omitted_count": omitted,
        "budget": effective_budget})))
}
// </brique:capacity>

/// The lines a projection chooses from: the thread by default; the journal itself for the follow-up kinds; the retained lines for
/// control and explicit message ids.
fn source(port: &dyn Port, cid: &str, journal: &Continuity, definition: &Value) -> Res<Vec<Value>> {
    let kinds: Vec<String> = py::list(definition.get("include_kinds")).iter().map(py::str_of).collect();
    if kinds.iter().any(|k| matches!(k.as_str(), "event" | "projection" | "error")) {
        return continuity_store::all_messages(port, cid);
    }
    if kinds.iter().any(|k| k == "control") || py::truthy(definition.get("message_ids")) {
        return Ok(journal.messages());
    }
    Ok(journal.thread().to_vec())
}

/// merge: the request completes the default projection and never silently removes its base.
pub fn merge_definitions(default: &Value, requested: &Value) -> Value {
    let mut out = py::obj(Some(default));
    for (key, value) in py::obj(Some(requested)) {
        if LIST_KEYS.contains(&key.as_str()) {
            let mut merged: Vec<Value> = Vec::new();
            for v in py::list(out.get(&key)).into_iter().chain(py::list(Some(&value))) {
                if !merged.iter().any(|m| py_eq(m, &v)) {
                    merged.push(v);
                }
            }
            out.insert(key, Value::Array(merged));
        } else if key == "correlation" {
            let mut merged = py::obj(out.get(&key));
            merged.extend(py::obj(Some(&value)));
            out.insert(key, Value::Object(merged));
        } else {
            out.insert(key, value);
        }
    }
    Value::Object(out)
}
