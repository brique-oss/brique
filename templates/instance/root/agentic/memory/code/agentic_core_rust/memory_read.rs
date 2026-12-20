/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! memory.read: for each memory reference, the content stored at the requested depth (memory/code/agentic_core_python/memory_read.py).

use std::collections::HashMap;

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{invalid, Res};
use crate::substrate::port::Port;
use crate::substrate::{memory, py};

pub const CAP: &str = "memory.read";

fn error(reference: &Value, code: &str, reason: &str, message: &str) -> Value {
    json!({"memory": reference, "ok": false, "error": {"code": code, "message": message, "reason": reason}})
}

enum Target {
    Path(String),
    Failed(String, String, String),
}

/// The most relating memories one search examines (as memory.perceive).
const SCAN: i64 = 400;

// <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

// <brique:capacity name="memory.read">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #validate: references and depth, grouped by Context -----------------------------------------------------
    // <brique:section id="#validate">
    let refs = match params.get("memories") {
        Some(Value::Array(list)) if !list.is_empty() => list.clone(),
        _ => return Err(invalid("memories is required: a non-empty list of element_ref of kind document", Map::new())),
    };
    let depth = params.get("depth").cloned().unwrap_or(Value::Null);
    let refs = refs.iter().map(|r| memory::check_ref(r, &["document"], "a memory reference")).collect::<Res<Vec<_>>>()?;
    if !depth.as_str().is_some_and(|d| memory::READ_DEPTHS.contains(&d)) {
        return Err(invalid("depth must be evocation, description or full", crate::details! {"depth": depth}));
    }
    let depth = py::str_of(&depth);
    let with_relations = match params.get("relations") {
        None | Some(Value::Null) => false,
        Some(Value::Bool(b)) => *b,
        Some(other) => return Err(invalid("relations is a boolean", crate::details! {"relations": other})),
    };
    let mut groups: Vec<(String, Vec<String>)> = Vec::new();
    for r in &refs {
        let (ctx, name) = (py::str_of(&r["ctx_id"]), py::str_of(&r["name"]));
        match groups.iter_mut().find(|(c, _)| *c == ctx) {
            Some((_, names)) => {
                if !names.contains(&name) {
                    names.push(name);
                }
            }
            None => groups.push((ctx, vec![name])),
        }
    }
    // --- #resolve: at most two reflexive calls per Context, whatever the number of memories in it --------------------
    // <brique:section id="#resolve">
    let mut resolved: HashMap<(String, String), Target> = HashMap::new();
    let mut declared: HashMap<(String, String), Vec<Value>> = HashMap::new(); // the relations each memory declares, from its descriptor
    for (ctx_id, names) in &groups {
        // <brique:section id="#descriptors">
        // <brique:section id="#paths">
        let both = memory::read_objectives(port, ctx_id, names).and_then(|o| Ok((o, memory::read_targets(port, ctx_id, names)?)));
        let (objectives, targets) = match both {
            Err(f) if f.is_agentic() => {
                for name in names {
                    resolved.insert((ctx_id.clone(), name.clone()), Target::Failed(f.code().into(), f.reason.clone(), f.message.clone()));
                }
                continue;
            }
            other => other?,
        };
        for name in names {
            let (found, objective) = objectives.get(name).cloned().unwrap_or((false, Value::Null));
            let branch = if found { memory::memory_branch(&json!({"objective": objective})) } else { None };
            let failed = |c: &str, r: &str, m: &str| Target::Failed(c.into(), r.into(), m.into());
            let target = if !found {
                failed("not_found", "not_found", "no such Document in this Context")
            } else if branch.is_none() {
                failed("invalid", "not_a_memory", "this Document is not a memory")
            } else if branch.as_ref().and_then(|b| b.get("state")).and_then(Value::as_str) != Some(memory::READY) {
                failed("refused", "not_ready", "this memory is not ready")
            } else {
                declared.insert((ctx_id.clone(), name.clone()), memory::relations_of(branch.as_ref()));
                match targets.get(name) {
                    Some((true, path)) => Target::Path(py::str_of(path)),
                    _ => failed("not_found", "not_found", "the substance of this memory cannot be resolved"),
                }
            };
            resolved.insert((ctx_id.clone(), name.clone()), target);
        }
    }
    // --- #load + #extract: each substance decoded once, the requested depth taken in the order of the request ---------
    let mut loaded: HashMap<(String, String), Result<Value, (String, String, String)>> = HashMap::new();
    let mut results = Vec::new();
    for r in &refs {
        let key = (py::str_of(&r["ctx_id"]), py::str_of(&r["name"]));
        let path = match &resolved[&key] {
            Target::Failed(c, re, m) => {
                results.push(error(r, c, re, m));
                continue;
            }
            Target::Path(p) => p.clone(),
        };
        if !loaded.contains_key(&key) {
            // <brique:section id="#load">
            let value = match port.file_read(&path).and_then(|text| memory::check_substance(&text)) {
                Ok(v) => Ok(v),
                Err(f) if f.class == "FileNotFoundError" => Err(("not_found".into(), "not_found".into(), "the substance file is missing".into())),
                Err(f) if !f.is_agentic() => {
                    Err(("invalid".into(), "invalid_substance".into(), format!("the substance cannot be read as a memory: {}", f.message)))
                }
                Err(f) => return Err(f),
            };
            loaded.insert(key.clone(), value);
        }
        match &loaded[&key] {
            Err((c, re, m)) => results.push(error(r, c, re, m)),
            Ok(value) => {
                // <brique:section id="#extract">
                let content = if depth == "full" { value.clone() } else { value[depth.as_str()].clone() };
                results.push(json!({"memory": r, "depth": depth, "content": content, "ok": true}));
            }
        }
    }
    // --- #relations: only when asked, so that a reading without them is exactly as before ------------------------------------
    // <brique:section id="#relations">
    if with_relations {
        let mut keys: Vec<(String, String)> = Vec::new();
        for r in results.iter().filter(|r| py::truthy(r.get("ok"))) {
            let key = (py::str_of(&r["memory"]["ctx_id"]), py::str_of(&r["memory"]["name"]));
            if !keys.contains(&key) {
                keys.push(key);
            }
        }
        let (related, _missed) = memory::related_by(port, &keys, SCAN);
        for r in results.iter_mut().filter(|r| py::truthy(r.get("ok"))) {
            let key = (py::str_of(&r["memory"]["ctx_id"]), py::str_of(&r["memory"]["name"]));
            r["relations"] = json!(declared.get(&key).cloned().unwrap_or_default());
            if let Some(Value::Object(extra)) = related.get(&key) {
                for (k, v) in extra {
                    r[k.as_str()] = v.clone();
                }
            }
        }
    }
    let total = results.len();
    Ok(obj(json!({"results": results, "total": total})))
}
// </brique:capacity>
