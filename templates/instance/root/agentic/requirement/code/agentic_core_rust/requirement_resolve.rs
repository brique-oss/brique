/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! requirement.resolve: close an open, ready Requirement, its terminal status and its resolution together, only if it is still open
//! (requirement/code/agentic_core_python/requirement_resolve.py).

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{consistency, not_found, Fault, Res};
use crate::substrate::port::Port;
use crate::substrate::{memory, py, requirement};

pub const CAP: &str = "requirement.resolve";

/// The requirement branch of the descriptor as it is now, or the error that says why there is none to resolve.
fn current(port: &dyn Port, ctx_id: &str, name: &str) -> Res<Value> {
    let out = requirement::reflexive(port, ctx_id, "read.meaning",
        &json!({"input": [{"element_kind": "document", "element_name": name, "sections": ["objective"]}]}))?;
    let entry = py::list(out.get("result")).into_iter().find(|i| i.get("element_name").and_then(Value::as_str) == Some(name));
    let Some(entry) = entry.filter(|e| py::truthy(e.get("ok"))) else {
        return Err(not_found("no such Requirement Document in this Context", crate::details! {"context": ctx_id, "id": name}));
    };
    let objective = py::obj(entry.get("descriptor")).get("objective").cloned().unwrap_or(Value::Null);
    let Some(branch) = requirement::branch_of(&objective) else {
        return Err(Fault::engine("invalid", "not_a_requirement", "this Document is not a Requirement", crate::details! {"context": ctx_id, "id": name}));
    };
    if branch.get("state").and_then(Value::as_str) != Some(requirement::READY) {
        return Err(Fault::engine("refused", "not_ready", "this Requirement is not ready", crate::details! {"context": ctx_id, "id": name}));
    }
    Ok(branch)
}

/// A terminal Requirement: the same resolution is confirmed (true); another one is a conflict. An open one: false.
fn settled(branch: &Value, status: &Value, resolution: &Value, ctx_id: &str, name: &str) -> Res<bool> {
    let now = branch.get("status").cloned().unwrap_or(Value::Null);
    if !now.as_str().is_some_and(|s| requirement::TERMINAL.contains(&s)) {
        return Ok(false);
    }
    if &now == status && branch.get("resolution") == Some(resolution) {
        return Ok(true);
    }
    Err(consistency("this Requirement is already resolved otherwise", crate::details! {
        "context": ctx_id, "id": name, "status": now, "resolution": branch.get("resolution").cloned().unwrap_or(Value::Null)}))
}

/// One item, applied at once by the engine: tested open and ready, then closed with its resolution (a compare-and-set on the descriptor).
pub fn operations(status: &Value, resolution: &Value) -> Value {
    json!([{"op": "test", "path": ["objective", "requirement", "state"], "value": requirement::READY},
        {"op": "test", "path": ["objective", "requirement", "status"], "value": requirement::OPEN},
        {"op": "set", "path": ["objective", "requirement", "status"], "value": status},
        {"op": "set", "path": ["objective", "requirement", "resolution"], "value": resolution}])
}

// <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

// <brique:capacity name="requirement.resolve">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #validate -------------------------------------------------------------------------------------------------
    // <brique:section id="#validate">
    let reference = memory::check_ref(params.get("requirement").unwrap_or(&Value::Null), &["document"], "requirement")?;
    let status = params.get("status").cloned().unwrap_or(Value::Null);
    let resolution = requirement::check_resolution(&status, params.get("resolution").unwrap_or(&Value::Null))?;
    let (ctx_id, name) = (py::str_of(&reference["ctx_id"]), py::str_of(&reference["name"]));
    // --- #current: a terminal Requirement is answered without any write ---------------------------------------------
    // <brique:section id="#current">
    let mut resolved = !settled(&current(port, &ctx_id, &name)?, &status, &resolution, &ctx_id, &name)?;
    // --- #patch: status and resolution in one conditional item ----------------------------------------------------------
    // <brique:section id="#patch">
    if resolved {
        let patched = requirement::item(&requirement::reflexive(port, &ctx_id, "edit.patch_meaning", &json!({"items": [{
            "type": "document", "name": name, "semantic_patch": {"operations": operations(&status, &resolution)}}]}))?);
        if !py::truthy(patched.get("ok")) {
            // another resolution may have closed it since #current: the descriptor says which outcome this one has, never a second write
            if !settled(&current(port, &ctx_id, &name)?, &status, &resolution, &ctx_id, &name)? {
                let error = py::obj(patched.get("error"));
                let code = if py::truthy(error.get("code")) { py::str_of(&error["code"]) } else { "internal".into() };
                let message = if py::truthy(error.get("message")) { py::str_of(&error["message"]) } else { "the Requirement could not be resolved".into() };
                return Err(Fault::engine(&code, "resolve_failed", message, crate::details! {"context": ctx_id, "id": name}));
            }
            resolved = false;
        }
    }
    // --- #publish ----------------------------------------------------------------------------------------------------
    // <brique:section id="#publish">
    let indexed = requirement::discoverable(port, &ctx_id, &name, "objective.requirement.status", &py::str_of(&status))?;
    // --- #confirm ----------------------------------------------------------------------------------------------------
    // <brique:section id="#confirm">
    Ok(obj(json!({"requirement": reference, "status": status, "resolved": resolved, "indexed": indexed})))
}
// </brique:capacity>
