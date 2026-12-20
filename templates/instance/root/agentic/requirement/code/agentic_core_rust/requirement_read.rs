/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! requirement.read: for each Requirement reference, the content stored at the requested depth and its status
//! (requirement/code/agentic_core_python/requirement_read.py).

use std::collections::HashMap;

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{invalid, Res};
use crate::substrate::port::Port;
use crate::substrate::{memory, py, requirement};

pub const CAP: &str = "requirement.read";

fn error(reference: &Value, code: &str, reason: &str, message: &str) -> Value {
    json!({"requirement": reference, "ok": false, "error": {"code": code, "message": message, "reason": reason}})
}

/// The whole Requirement: the need as expressed, and from the descriptor its meanings, associations and, when closed, its resolution.
fn full(substance: &Value, branch: &Value) -> Value {
    let mut content = py::obj(Some(substance));
    content.insert("semantic".into(), branch.get("meaning").filter(|m| m.is_object()).cloned().unwrap_or(json!({})));
    content.insert("associated_element_id".into(), json!(py::list(branch.get("associated_element_id"))));
    if let Some(resolution) = branch.get("resolution").filter(|r| r.is_object()) {
        content.insert("resolution".into(), resolution.clone());
    }
    Value::Object(content)
}

enum Target {
    Found(String, Value),
    Failed(String, String, String),
}

// <brique:capacity name="requirement.read">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #validate: references and depth, grouped by Context -----------------------------------------------------
    // <brique:section id="#validate">
    let refs = match params.get("requirements") {
        Some(Value::Array(list)) if !list.is_empty() => list.clone(),
        _ => return Err(invalid("requirements is required: a non-empty list of element_ref of kind document", Map::new())),
    };
    let depth = params.get("depth").cloned().unwrap_or(Value::Null);
    let refs = refs.iter().map(|r| memory::check_ref(r, &["document"], "a requirement reference")).collect::<Res<Vec<_>>>()?;
    if !depth.as_str().is_some_and(|d| requirement::READ_DEPTHS.contains(&d)) {
        return Err(invalid("depth must be evocation, description or full", crate::details! {"depth": depth}));
    }
    let depth = py::str_of(&depth);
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
    // --- #resolve: at most two reflexive calls per Context, whatever the number of Requirements in it ----------------
    // <brique:section id="#resolve">
    let mut resolved: HashMap<(String, String), Target> = HashMap::new();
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
            let branch = if found { requirement::branch_of(&objective) } else { None };
            let failed = |c: &str, r: &str, m: &str| Target::Failed(c.into(), r.into(), m.into());
            let target = match branch {
                _ if !found => failed("not_found", "not_found", "no such Document in this Context"),
                None => failed("invalid", "not_a_requirement", "this Document is not a Requirement"),
                Some(b) if b.get("state").and_then(Value::as_str) != Some(requirement::READY) => failed("refused", "not_ready", "this Requirement is not ready"),
                Some(b) => match targets.get(name) {
                    Some((true, path)) => Target::Found(py::str_of(path), b),
                    _ => failed("not_found", "not_found", "the substance of this Requirement cannot be resolved"),
                },
            };
            resolved.insert((ctx_id.clone(), name.clone()), target);
        }
    }
    // --- #load + #extract: each substance decoded once, the requested depth taken in the order of the request ---------
    let mut loaded: HashMap<(String, String), Result<Value, (String, String, String)>> = HashMap::new();
    let mut results = Vec::new();
    for r in &refs {
        let key = (py::str_of(&r["ctx_id"]), py::str_of(&r["name"]));
        let (path, branch) = match &resolved[&key] {
            Target::Failed(c, re, m) => {
                results.push(error(r, c, re, m));
                continue;
            }
            Target::Found(p, b) => (p.clone(), b.clone()),
        };
        if !loaded.contains_key(&key) {
            // <brique:section id="#load">
            let value = match port.file_read(&path).and_then(|text| requirement::check_substance(&text)) {
                Ok(v) => Ok(v),
                Err(f) if f.class == "FileNotFoundError" => Err(("not_found".into(), "not_found".into(), "the substance file is missing".into())),
                Err(f) if !f.is_agentic() => {
                    Err(("invalid".into(), "invalid_substance".into(), format!("the substance cannot be read as a Requirement: {}", f.message)))
                }
                Err(f) => return Err(f),
            };
            loaded.insert(key.clone(), value);
        }
        match &loaded[&key] {
            Err((c, re, m)) => results.push(error(r, c, re, m)),
            Ok(value) => {
                // <brique:section id="#extract">
                let content = if depth == "full" { full(value, &branch) } else { value[depth.as_str()].clone() };
                results.push(json!({"requirement": r, "depth": depth, "content": content, "status": branch.get("status").cloned().unwrap_or(Value::Null), "ok": true}));
            }
        }
    }
    let total = results.len();
    Ok(obj(json!({"results": results, "total": total})))
}
// </brique:capacity>
