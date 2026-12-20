/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! memory.memorize: validate a memory candidate, then create, write and publish exactly one memory Document from it, and confirm its
//! identity (memory/code/agentic_core_python/memory_memorize.py).

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{consistency, not_found, Fault, Res};
use crate::substrate::port::Port;
use crate::substrate::{event, memory, py};

pub const CAP: &str = "memory.memorize";
const UNREACHABLE: &[&str] = &["context_unreachable", "unknown_context", "context_not_found"];

/// A reflexive call on the Context of the memory: a Context the engine cannot reach is not_found, any other error is the engine's.
fn reflexive(port: &dyn Port, ctx_id: &str, cap: &str, params: &Value) -> Res<Map<String, Value>> {
    match port.call_capacity(&format!("{ctx_id}/{cap}"), params, "reflexive", None) {
        Err(f) if f.is_agentic() && (UNREACHABLE.contains(&f.reason.as_str()) || (f.code() == "unavailable" && f.message.contains("unreachable"))) => {
            Err(not_found("candidate.context is not a Context of the instance", crate::details! {"context": ctx_id}))
        }
        other => other,
    }
}

/// Is the Document found ready by meaning.query? The projection is refreshed by the instance after an edit: asked again for a bounded time.
fn discoverable(port: &dyn Port, ctx_id: &str, name: &str) -> Res<bool> {
    let filters = json!([{"path": "objective.name", "op": "EQ", "value": name}, {"path": "objective.memory.state", "op": "EQ", "value": memory::READY}]);
    let deadline = event::monotonic() + 5.0;
    let mut pause = 0.02;
    loop {
        let out = port.call_capacity("/root/meaning.query", &json!({"ctx_id": ctx_id, "ctx_mode": "strict", "filters": filters, "limit": 1}), "reflexive", None)?;
        if py::list(out.get("result")).iter().any(|r| r.get("name").and_then(Value::as_str) == Some(name)) {
            return Ok(true);
        }
        if event::monotonic() >= deadline {
            return Ok(false);
        }
        event::sleep(pause);
        pause = (pause * 2.0).min(0.2);
    }
}

fn unresolved(ctx_id: &str, name: &str) -> Fault {
    Fault::engine("internal", "substance_unresolved", "the substance of the memory Document cannot be resolved", crate::details! {"context": ctx_id, "id": name})
}

/// A ready memory whose substance file is missing, empty or not a memory is rewritten from the same candidate.
fn restore_substance(port: &dyn Port, ctx_id: &str, name: &str, content: &Value) -> Res<()> {
    let (found, path) = memory::read_targets(port, ctx_id, &[name.to_string()])?.remove(name).unwrap_or((false, Value::Null));
    if !found {
        return Err(unresolved(ctx_id, name));
    }
    let path = py::str_of(&path);
    match port.file_read(&path).and_then(|text| memory::check_substance(&text)) {
        Ok(existing) if &existing == content => return Ok(()),
        Ok(_) => {}
        Err(f) if !f.is_agentic() => {} // missing, unreadable or not a memory
        Err(f) => return Err(f),
    }
    port.file_write(&path, content)
}

fn item(out: &Map<String, Value>) -> Value {
    py::list(out.get("result")).first().filter(|i| i.is_object()).cloned().unwrap_or(json!({}))
}

/// One read.meaning per Context of the relations, with the rights of the caller's route: a name that is absent, not a memory, not ready or
/// not readable is relation_not_found, correctable by the pilot (agentic_memory section 92).
fn check_related(port: &dyn Port, relations: &[Value]) -> Res<()> {
    let mut groups: Vec<(String, Vec<Value>)> = Vec::new();
    for relation in relations {
        let ctx = py::str_of(&relation["memory"]["ctx_id"]);
        match groups.iter_mut().find(|(c, _)| *c == ctx) {
            Some((_, members)) => members.push(relation.clone()),
            None => groups.push((ctx, vec![relation.clone()])),
        }
    }
    for (ctx_id, members) in groups {
        let names: Vec<String> = members.iter().map(|r| py::str_of(&r["memory"]["name"])).collect::<std::collections::BTreeSet<_>>().into_iter().collect();
        let objectives = match memory::read_objectives(port, &ctx_id, &names) {
            Err(f) if f.is_agentic() => std::collections::HashMap::new(), // an unreachable or unreadable Context: none of its memories is found
            other => other?,
        };
        for relation in members {
            let (found, objective) = objectives.get(&py::str_of(&relation["memory"]["name"])).cloned().unwrap_or((false, Value::Null));
            let branch = if found { memory::memory_branch(&json!({"objective": objective})) } else { None };
            if branch.and_then(|b| b.get("state").and_then(Value::as_str).map(String::from)).as_deref() != Some(memory::READY) {
                return Err(not_found(
                    "a related memory is not a ready memory that can be read: name an existing memory",
                    crate::details! {"problem": "relation_not_found", "relation": relation},
                ));
            }
        }
    }
    Ok(())
}

// <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

// <brique:import name="/root/agentic/memory/memory.candidate.validate" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/memory/memory.document.compose" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="memory.memorize">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #validate -------------------------------------------------------------------------------------------------
    let candidate = port.call("/root/agentic/memory/memory.candidate.validate", &json!({"candidate": params.get("candidate")}))?["candidate"].clone();
    let (ctx_id, name) = (py::str_of(&candidate["context"]), py::str_of(&candidate["id"]));
    // --- #relate: every related memory is a ready memory the caller can read; nothing of it is written --------------------
    // <brique:section id="#relate">
    check_related(port, &py::list(candidate.get("relations")))?;
    let composed = port.call("/root/agentic/memory/memory.document.compose", &json!({"candidate": candidate}))?;
    let fingerprint = py::str_of(&composed["candidate_hash"]);
    let descriptor = composed["descriptor"].clone();
    let content = composed["substance"].clone();
    // --- #create, or #reconcile with the Document of the same name ---------------------------------------------------
    let text = py::dumps(&descriptor, py::Dumps { sort_keys: false, ensure_ascii: false, compact: false });
    // <brique:section id="#calls">
    // <brique:section id="#create">
    let created = item(&reflexive(port, &ctx_id, "edit.create", &json!({"items": [{"type": "document", "name": name, "content_json": text}]}))?);
    let mut state = json!(memory::PENDING);
    // <brique:section id="#reconcile">
    if !py::truthy(created.get("ok")) {
        let error = py::obj(created.get("error"));
        let details = py::obj(error.get("details"));
        if details.get("reason").and_then(Value::as_str) != Some("exists") && error.get("code").and_then(Value::as_str) != Some("conflict") {
            let code = if py::truthy(error.get("code")) { py::str_of(&error["code"]) } else { "internal".into() };
            let reason = if py::truthy(details.get("reason")) { py::str_of(&details["reason"]) } else { "edit_create_failed".into() };
            let message = if py::truthy(error.get("message")) { py::str_of(&error["message"]) } else { "the memory Document could not be created".into() };
            return Err(Fault::engine(&code, &reason, message, crate::details! {"context": ctx_id, "id": name}));
        }
        let (found, objective) = memory::read_objectives(port, &ctx_id, &[name.clone()])?.remove(&name).unwrap_or((false, Value::Null));
        let branch = if found { memory::memory_branch(&json!({"objective": objective})) } else { None };
        let Some(branch) = branch else {
            return Err(consistency("a Document of this name exists in candidate.context and is not a memory", crate::details! {"context": ctx_id, "id": name}));
        };
        if branch.get("candidate_hash") != Some(&json!(fingerprint)) {
            return Err(consistency("another memory of this id exists in candidate.context: choose another id", crate::details! {"context": ctx_id, "id": name}));
        }
        state = branch.get("state").cloned().unwrap_or(Value::Null); // the same memorisation: pending is resumed, ready is confirmed
    }
    let was_created = py::truthy(created.get("ok"));
    if state == memory::READY {
        restore_substance(port, &ctx_id, &name, &content)?;
    } else {
        // --- #write: the path is the engine's, from the architectural identity; the file is replaced at once ----------------
        // <brique:section id="#write">
        let (found, path) = memory::read_targets(port, &ctx_id, &[name.clone()])?.remove(&name).unwrap_or((false, Value::Null));
        if !found {
            return Err(unresolved(&ctx_id, &name));
        }
        port.file_write(&py::str_of(&path), &content)?;
        // --- #publish: ready, then indexed before ready is reported ----------------------------------------------------------
        // <brique:section id="#publish">
        let patched = item(&reflexive(port, &ctx_id, "edit.patch_meaning", &json!({"items": [{"type": "document", "name": name,
            "semantic_patch": {"operations": [{"op": "set", "path": ["objective", "memory", "state"], "value": memory::READY}]}}]}))?);
        if !py::truthy(patched.get("ok")) {
            let error = py::obj(patched.get("error"));
            let code = if py::truthy(error.get("code")) { py::str_of(&error["code"]) } else { "internal".into() };
            let message = if py::truthy(error.get("message")) { py::str_of(&error["message"]) } else { "the memory could not be marked ready".into() };
            return Err(Fault::engine(&code, "publish_failed", message, crate::details! {"context": ctx_id, "id": name}));
        }
    }
    let indexed = discoverable(port, &ctx_id, &name)?;
    // --- #confirm ----------------------------------------------------------------------------------------------------
    // <brique:section id="#confirm">
    Ok(obj(json!({"memory": memory::ref_of(&ctx_id, &name, "document"), "state": if indexed { memory::READY } else { memory::PENDING },
        "created": was_created, "indexed": indexed})))
}
// </brique:capacity>
