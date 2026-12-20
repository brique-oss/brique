/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! requirement.emit: validate a requirement candidate, then create, write and publish exactly one open Requirement Document from it,
//! and confirm its identity (requirement/code/agentic_core_python/requirement_emit.py).

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{consistency, Fault, Res};
use crate::substrate::port::Port;
use crate::substrate::{memory, py, requirement};

pub const CAP: &str = "requirement.emit";

fn unresolved(ctx_id: &str, name: &str) -> Fault {
    Fault::engine("internal", "substance_unresolved", "the substance of the Requirement Document cannot be resolved", crate::details! {"context": ctx_id, "id": name})
}

/// A ready Requirement whose substance file is missing, empty or no longer this need is rewritten from the same candidate.
fn restore_substance(port: &dyn Port, ctx_id: &str, name: &str, content: &Value) -> Res<()> {
    let (found, path) = memory::read_targets(port, ctx_id, &[name.to_string()])?.remove(name).unwrap_or((false, Value::Null));
    if !found {
        return Err(unresolved(ctx_id, name));
    }
    let path = py::str_of(&path);
    match port.file_read(&path).and_then(|text| requirement::check_substance(&text)) {
        Ok(existing) if &existing == content => return Ok(()),
        Ok(_) => {}
        Err(f) if !f.is_agentic() => {} // missing, unreadable or not this need
        Err(f) => return Err(f),
    }
    port.file_write(&path, content)
}

fn text_or(value: Option<&Value>, default: &str) -> String {
    if py::truthy(value) { py::str_of(value.unwrap_or(&Value::Null)) } else { default.into() }
}

// <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

// <brique:import name="/root/agentic/requirement/requirement.candidate.validate" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/requirement/requirement.document.compose" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="requirement.emit">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #validate -------------------------------------------------------------------------------------------------
    let candidate = port.call("/root/agentic/requirement/requirement.candidate.validate", &json!({"candidate": params.get("candidate")}))?["candidate"].clone();
    let (ctx_id, name) = (py::str_of(&candidate["context"]), py::str_of(&candidate["id"]));
    let composed = port.call("/root/agentic/requirement/requirement.document.compose", &json!({"candidate": candidate}))?;
    let fingerprint = py::str_of(&composed["candidate_hash"]);
    let descriptor = composed["descriptor"].clone();
    let content = composed["substance"].clone();
    // --- #create, or #reconcile with the Document of the same name ---------------------------------------------------
    let text = py::dumps(&descriptor, py::Dumps { sort_keys: false, ensure_ascii: false, compact: false });
    // <brique:section id="#calls">
    // <brique:section id="#create">
    let created = requirement::item(&requirement::reflexive(port, &ctx_id, "edit.create",
        &json!({"items": [{"type": "document", "name": name, "content_json": text}]}))?);
    let (mut state, mut status) = (json!(requirement::PENDING), json!(requirement::OPEN));
    // <brique:section id="#reconcile">
    if !py::truthy(created.get("ok")) {
        let error = py::obj(created.get("error"));
        let details = py::obj(error.get("details"));
        if details.get("reason").and_then(Value::as_str) != Some("exists") && error.get("code").and_then(Value::as_str) != Some("conflict") {
            return Err(Fault::engine(&text_or(error.get("code"), "internal"), &text_or(details.get("reason"), "edit_create_failed"),
                text_or(error.get("message"), "the Requirement Document could not be created"), crate::details! {"context": ctx_id, "id": name}));
        }
        let (found, objective) = memory::read_objectives(port, &ctx_id, &[name.clone()])?.remove(&name).unwrap_or((false, Value::Null));
        let branch = if found { requirement::branch_of(&objective) } else { None };
        let Some(branch) = branch else {
            return Err(consistency("a Document of this name exists in candidate.context and is not a Requirement", crate::details! {"context": ctx_id, "id": name}));
        };
        if branch.get("candidate_hash") != Some(&json!(fingerprint)) {
            return Err(consistency("another Requirement of this id exists in candidate.context: choose another id", crate::details! {"context": ctx_id, "id": name}));
        }
        // the same emission: pending is resumed, ready is confirmed, never reopened
        state = branch.get("state").cloned().unwrap_or(Value::Null);
        status = branch.get("status").cloned().unwrap_or(Value::Null);
    }
    let was_created = py::truthy(created.get("ok"));
    if state == requirement::READY {
        restore_substance(port, &ctx_id, &name, &content)?;
    } else {
        // --- #write: the path is the engine's, from the architectural identity; the file is replaced at once ----------------
        // <brique:section id="#write">
        let (found, path) = memory::read_targets(port, &ctx_id, &[name.clone()])?.remove(&name).unwrap_or((false, Value::Null));
        if !found {
            return Err(unresolved(&ctx_id, &name));
        }
        port.file_write(&py::str_of(&path), &content)?;
        // --- #publish: ready (the state only, never the status), then indexed before ready is reported -------------------
        // <brique:section id="#publish">
        let patched = requirement::item(&requirement::reflexive(port, &ctx_id, "edit.patch_meaning", &json!({"items": [{"type": "document", "name": name,
            "semantic_patch": {"operations": [{"op": "set", "path": ["objective", "requirement", "state"], "value": requirement::READY}]}}]}))?);
        if !py::truthy(patched.get("ok")) {
            let error = py::obj(patched.get("error"));
            return Err(Fault::engine(&text_or(error.get("code"), "internal"), "publish_failed",
                text_or(error.get("message"), "the Requirement could not be marked ready"), crate::details! {"context": ctx_id, "id": name}));
        }
    }
    let indexed = requirement::discoverable(port, &ctx_id, &name, "objective.requirement.state", requirement::READY)?;
    // --- #confirm ----------------------------------------------------------------------------------------------------
    // <brique:section id="#confirm">
    Ok(obj(json!({"requirement": memory::ref_of(&ctx_id, &name, "document"),
        "state": if indexed { requirement::READY } else { requirement::PENDING }, "status": status, "created": was_created, "indexed": indexed})))
}
// </brique:capacity>
