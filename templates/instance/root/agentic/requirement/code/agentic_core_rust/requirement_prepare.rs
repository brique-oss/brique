/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! requirement.prepare: an intended Context and the elements involved become what the pilot needs to formulate a Requirement
//! (requirement/code/agentic_core_python/requirement_prepare.py).

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{invalid, not_found, Res};
use crate::substrate::port::Port;
use crate::substrate::{memory, py, requirement};

pub const CAP: &str = "requirement.prepare";
const PROMPT_CONTEXT: &str = "/root/agentic/prompt";
const PROMPT: &str = "requirement_emit";
const SCHEMAS: &[&str] = &["requirement_candidate", "element_ref"];
const DEFAULT_LIMIT: i64 = 20;
const DEFAULT_VOCABULARY_BYTES: i64 = 8192;

/// A gabarit as the pilot reads it: without the documentation keys that only explain it.
fn strip(value: &Value) -> Value {
    match value {
        Value::Object(o) => Value::Object(o.iter().filter(|(k, _)| !k.starts_with('_')).map(|(k, v)| (k.clone(), strip(v))).collect()),
        other => other.clone(),
    }
}

fn size(value: &Value) -> usize {
    py::dumps(value, py::Dumps { sort_keys: false, ensure_ascii: false, compact: false }).len()
}

/// The vocabulary cut to its bound, whole branches first, the cut said: never a partial view presented as complete.
fn bounded(vocabulary: &Map<String, Value>, limit: i64) -> (Value, bool) {
    if size(&Value::Object(vocabulary.clone())) as i64 <= limit {
        return (Value::Object(vocabulary.clone()), false);
    }
    let mut keys: Vec<&String> = vocabulary.keys().collect();
    keys.sort();
    let mut kept = Map::new();
    for key in keys {
        let mut trial = kept.clone();
        trial.insert(key.clone(), vocabulary[key.as_str()].clone());
        if size(&Value::Object(trial.clone())) as i64 > limit {
            break;
        }
        kept = trial;
    }
    (Value::Object(kept), true)
}

// <brique:import name="/root/agentic/prompt/requirement_emit" signature="matter" resolution="engine_external">
// <brique:import name="/root/vocabulary.query" signature="capacity" resolution="engine_external">

// <brique:capacity name="requirement.prepare">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #situation --------------------------------------------------------------------------------------------------
    // <brique:section id="#situation">
    let context = params.get("context").cloned().unwrap_or(Value::Null);
    if !memory::valid_context(Some(&context)) {
        return Err(invalid("context is required: the absolute canonical path of the Context responsible for the need", Map::new()));
    }
    let Value::Array(elements) = py::or(params.get("elements"), json!([])) else {
        return Err(invalid("elements must be a list of element_ref", Map::new()));
    };
    let elements = elements.iter().map(|e| memory::check_ref(e, requirement::ELEMENT_KINDS, "an element")).collect::<Res<Vec<_>>>()?;
    let limit = py::or(params.get("limit"), json!(DEFAULT_LIMIT));
    let vocabulary_bytes = py::or(params.get("vocabulary_bytes"), json!(DEFAULT_VOCABULARY_BYTES));
    let mut unavailable: Vec<Value> = Vec::new();
    // --- #perceive, #disposition, #schemas, #vocabulary: all four are asked, whatever the others answer -----------------
    // <brique:section id="#perceive">
    let perceived = match port.call(requirement::PERCEIVE, &json!({"contexts": [context], "elements": elements, "status": [requirement::OPEN], "limit": limit})) {
        Ok(p) => Value::Object(p),
        Err(f) if f.is_agentic() => {
            unavailable.push(json!({"kind": "requirements", "reason": f.reason}));
            json!({"requirements": [], "truncated": false, "unavailable": []})
        }
        Err(f) => return Err(f),
    };
    // <brique:section id="#disposition">
    let prompt = match port.matter_read_text(PROMPT_CONTEXT, PROMPT) {
        Err(f) if f.is("NotFound") => Err(not_found("the disposition of formulation is missing (Matter requirement_emit of /root/agentic/prompt)", Map::new())),
        other => other,
    };
    // <brique:section id="#schemas">
    let schemas = (|| -> Res<(Value, Value)> {
        let input: Vec<Value> = SCHEMAS.iter().map(|n| json!({"element_kind": "schema", "element_name": n, "sections": ["functional"]})).collect();
        let out = port.call_capacity(&format!("{}/read.meaning", requirement::CONTEXT), &json!({"input": input}), "reflexive", None)?;
        let items = py::list(out.get("result"));
        let by_name = |n: &str| items.iter().find(|i| i.get("element_name").and_then(Value::as_str) == Some(n)).cloned();
        if !by_name("requirement_candidate").is_some_and(|i| py::truthy(i.get("ok"))) {
            return Err(not_found("the schema requirement_candidate of /root/agentic/requirement is missing", Map::new()));
        }
        let gabarit = |n: &str| strip(&py::or(py::obj(by_name(n).unwrap_or(json!({})).get("descriptor")).get("functional"), json!({})));
        Ok((gabarit("requirement_candidate"), json!({"element_ref": gabarit("element_ref")})))
    })();
    // <brique:section id="#vocabulary">
    let vocabulary = match port.call_capacity("/root/vocabulary.query", &json!({"axis": "objective", "path": "requirement.meaning"}), "reflexive", None) {
        Err(f) if f.is("NotFound") => Ok((json!({}), false)), // no Requirement has a meaning yet: the normal first emission
        Err(f) if f.is_agentic() => {
            unavailable.push(json!({"kind": "vocabulary", "reason": f.reason}));
            Ok((json!({}), false))
        }
        Err(f) => Err(f),
        Ok(out) => Ok(bounded(&py::obj(out.get("vocabulary")), vocabulary_bytes.as_i64().unwrap_or(DEFAULT_VOCABULARY_BYTES))),
    };
    let prompt = prompt?;
    let (schema, referenced) = schemas?;
    let (vocab, vocab_cut) = vocabulary?;
    // --- #assemble ------------------------------------------------------------------------------------------------------
    // <brique:section id="#assemble">
    unavailable.extend(py::list(perceived.get("unavailable")));
    Ok(obj(json!({"context": context, "elements": elements, "prompt": prompt, "schema": schema, "referenced_schemas": referenced,
        "vocabulary": vocab, "vocabulary_truncated": vocab_cut, "requirements": py::or(perceived.get("requirements"), json!([])),
        "truncated": py::truthy(perceived.get("truncated")), "unavailable": unavailable,
        "emit": {"ref": requirement::EMIT, "target_type": "user"}})))
}
// </brique:capacity>
