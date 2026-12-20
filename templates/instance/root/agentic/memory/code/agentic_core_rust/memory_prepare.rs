/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! memory.prepare: an intended Context and the elements involved become what the pilot needs to formulate a qualified memory
//! (memory/code/agentic_core_python/memory_prepare.py). Served by agentic_core_rust for the subcontext memory.

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{invalid, not_found, Res};
use crate::substrate::port::Port;
use crate::substrate::{memory, py};

pub const CAP: &str = "memory.prepare";
const PROMPT_CONTEXT: &str = "/root/agentic/prompt";
const PROMPT: &str = "memory_memorize";
/// The candidate, then every gabarit it refers to.
const SCHEMAS: &[&str] = &["memory_candidate", "element_ref", "memory_relation"];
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

// <brique:import name="/root/agentic/prompt/memory_memorize" signature="matter" resolution="engine_external">
// <brique:import name="/root/vocabulary.query" signature="capacity" resolution="engine_external">

// <brique:capacity name="memory.prepare">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #situation --------------------------------------------------------------------------------------------------
    // <brique:section id="#situation">
    let context = params.get("context").cloned().unwrap_or(Value::Null);
    if !memory::valid_context(Some(&context)) {
        return Err(invalid("context is required: the absolute canonical path of the Context where the memory takes its meaning", Map::new()));
    }
    let Value::Array(elements) = py::or(params.get("elements"), json!([])) else {
        return Err(invalid("elements must be a list of element_ref", Map::new()));
    };
    let elements = elements.iter().map(|e| memory::check_ref(e, memory::ASSOCIATION_KINDS, "an element")).collect::<Res<Vec<_>>>()?;
    let limit = py::or(params.get("limit"), json!(DEFAULT_LIMIT));
    let vocabulary_bytes = py::or(params.get("vocabulary_bytes"), json!(DEFAULT_VOCABULARY_BYTES));
    let mut unavailable: Vec<Value> = Vec::new();
    // --- #perceive, #disposition, #schemas, #vocabulary: all four are asked, whatever the others answer -----------------
    // <brique:section id="#perceive">
    let perceived = match port.call(memory::PERCEIVE, &json!({"contexts": [context], "elements": elements, "limit": limit})) {
        Ok(p) => Value::Object(p),
        Err(f) if f.is_agentic() => {
            unavailable.push(json!({"kind": "memories", "reason": f.reason}));
            json!({"memories": [], "truncated": false, "unavailable": []})
        }
        Err(f) => return Err(f),
    };
    // <brique:section id="#disposition">
    let prompt = match port.matter_read_text(PROMPT_CONTEXT, PROMPT) {
        Err(f) if f.is("NotFound") => Err(not_found("the disposition of memorisation is missing (Matter memory_memorize of /root/agentic/prompt)", Map::new())),
        other => other,
    };
    // <brique:section id="#schemas">
    let schemas = (|| -> Res<(Value, Value)> {
        let input: Vec<Value> = SCHEMAS.iter().map(|n| json!({"element_kind": "schema", "element_name": n, "sections": ["functional"]})).collect();
        let out = port.call_capacity(&format!("{}/read.meaning", memory::CONTEXT), &json!({"input": input}), "reflexive", None)?;
        let items = py::list(out.get("result"));
        let by_name = |n: &str| items.iter().find(|i| i.get("element_name").and_then(Value::as_str) == Some(n)).cloned();
        if !by_name("memory_candidate").is_some_and(|i| py::truthy(i.get("ok"))) {
            return Err(not_found("the schema memory_candidate of /root/agentic/memory is missing", Map::new()));
        }
        let gabarit = |n: &str| strip(&py::or(py::obj(by_name(n).unwrap_or(json!({})).get("descriptor")).get("functional"), json!({})));
        let mut referenced = Map::new();
        for n in &SCHEMAS[1..] {
            referenced.insert(n.to_string(), gabarit(n));
        }
        Ok((gabarit("memory_candidate"), Value::Object(referenced)))
    })();
    // <brique:section id="#vocabulary">
    let vocabulary = match port.call_capacity("/root/vocabulary.query", &json!({"axis": "objective", "path": "memory.meaning"}), "reflexive", None) {
        Err(f) if f.is("NotFound") => Ok((json!({}), false)), // no memory has a meaning yet: the normal first memorisation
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
        "vocabulary": vocab, "vocabulary_truncated": vocab_cut, "memories": py::or(perceived.get("memories"), json!([])),
        "truncated": py::truthy(perceived.get("truncated")), "unavailable": unavailable,
        "memorize": {"ref": memory::MEMORIZE, "target_type": "user"}})))
}
// </brique:capacity>
