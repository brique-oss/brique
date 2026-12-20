/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! continuity.materialize: a recoverable multi-Matter operation (code/agentic_core_python/continuity_materialize.py). Order: journal, continuity
//! (the header, which references the journal), mailbox, runtime, parent, Structure. Each step accepts "already realized in the expected
//! state" as an idempotent success and fails with a consistency failure when what exists contradicts the request.

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{consistency, invalid, not_found, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, CONTEXT, FRAMEWORK_CONTEXT, FRAMEWORK_MATTER};
use crate::substrate::journal::append_trace;
use crate::substrate::locks::critical;
use crate::substrate::port::Port;
use crate::substrate::schemas::validate_state;
use crate::substrate::states::{initial_continuity, initial_mailbox, initial_runtime, matter_descriptor};
use crate::substrate::{continuity_store, pilot_ref, py};

pub const CAP: &str = "continuity.materialize";

/// `params.get(key) or None`, then a valid identifier.
fn optional_id(value: Option<&Value>) -> Res<Option<String>> {
    if py::truthy(value) {
        Ok(Some(check_continuity_id(value)?))
    } else {
        Ok(None)
    }
}

// <brique:import name="/root/agentic/mailbox/schema/mailbox_data" signature="schema" resolution="wrapper_internal">
// <brique:import name="/root/agentic/prompt/pilot_framework" signature="matter" resolution="engine_external">
// <brique:import name="/root/agentic/runtime/schema/runtime_data" signature="schema" resolution="wrapper_internal">

// <brique:capacity name="continuity.materialize">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #prepare ----------------------------------------------------------------
    // <brique:section id="#validate_identity">
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let ids = matter_ids(&cid)?;
    // <brique:section id="#validate_pilot">
    let reference = pilot_ref::normalize(params.get("pilot_ref"))?;
    let Some(initial_intention) = params.get("initial_intention").filter(|v| !v.is_null()) else {
        return Err(invalid("initial_intention is required", Map::new()));
    };
    // <brique:section id="#validate_parent">
    let parent_id = optional_id(params.get("parent_id"))?;
    if let Some(parent) = &parent_id {
        if !port.matter_exists(&matter_ids(parent)?.continuity, None)? {
            return Err(not_found("parent continuity does not exist", crate::details! {"parent_id": parent}));
        }
    }
    pilot_ref::ensure_exists(port, &reference)?;
    let frame = port.matter_read_text(FRAMEWORK_CONTEXT, FRAMEWORK_MATTER)?; // before any effect: a missing frame refuses the creation
    if frame.trim().is_empty() {
        return Err(invalid(
            "the cognitive frame of the pilots is empty",
            crate::details! {"context": FRAMEWORK_CONTEXT, "matter_id": FRAMEWORK_MATTER},
        ));
    }
    // lineage fields: only a succession passes them; a plain creation starts a new lineage
    // <brique:section id="#build_initial_state">
    let predecessor_id = optional_id(params.get("predecessor_id"))?;
    let mut lineage_id = if py::truthy(params.get("lineage_id")) { Some(py::str_of(&params["lineage_id"])) } else { None };
    let generation = params.get("generation").cloned().unwrap_or(json!(1));
    if let Some(predecessor) = &predecessor_id {
        let lineage = lineage_id.clone().unwrap_or_else(|| predecessor.clone());
        lineage_id = Some(check_continuity_id(Some(&json!(lineage)))?);
    }
    if !py::is_int(Some(&generation)) || generation.as_i64().unwrap_or(0) < 1 {
        return Err(invalid("generation must be a positive integer", Map::new()));
    }
    let wanted = initial_continuity(
        &cid,
        &reference,
        initial_intention,
        parent_id.as_deref(),
        params.get("current_intention"),
        lineage_id.as_deref(),
        generation.as_i64().unwrap_or(1),
        predecessor_id.as_deref(),
    );
    let states = [
        ("continuity", ids.continuity.clone(), wanted),
        ("mailbox", ids.mailbox.clone(), initial_mailbox(&cid)),
        ("runtime", ids.runtime.clone(), initial_runtime(&cid)),
    ];
    let mut created = false;
    // --- #create_core: the journal first, so journal_ref never designates an absent Matter ---
    // <brique:section id="#create_core">
    {
        let yielding = || port.yielding();
        let _lock = critical(&[cid.as_str()], Some(&yielding));
        // <brique:section id="#create_journal">
        if ensure_journal(port, &ids.journal, &cid)? {
            continuity_store::forget(&cid); // a new journal: no object of a previous incarnation may survive
            created = true;
        }
        // <brique:section id="#create_continuity">
        // <brique:section id="#create_mailbox">
        // <brique:section id="#create_runtime">
        for (kind, matter_id, state) in &states {
            validate_state(kind, state)?;
            created = ensure_matter(port, kind, matter_id, state, &cid)? || created;
        }
    }
    // --- #frame: the first line of the journal, the cognitive frame copied as it is now; the same id is recorded once -------
    // <brique:section id="#frame">
    append_trace(
        port,
        &cid,
        "framework",
        json!({"text": frame, "source": format!("{FRAMEWORK_CONTEXT}/{FRAMEWORK_MATTER}")}),
        None,
        None,
        Some(&format!("framework_{cid}")),
        Some(CONTEXT),
    )?;
    Ok(obj(json!({"continuity_id": cid, "parent_id": parent_id, "created": created})))
}
// </brique:capacity>

/// Create the empty journal (JSON Lines), or accept the existing one as the same creation.
fn ensure_journal(port: &dyn Port, matter_id: &str, cid: &str) -> Res<bool> {
    if !port.matter_exists(matter_id, None)? {
        match port.matter_create_empty(matter_id, &matter_descriptor("journal", matter_id, &format!("journal of continuity {cid}"))?) {
            Ok(_) => return Ok(true),
            Err(fault) if fault.is("EngineError") => {
                if !port.matter_exists(matter_id, None)? {
                    return Err(fault);
                }
            }
            Err(fault) => return Err(fault),
        }
    }
    port.matter_stat(matter_id)?;
    Ok(false)
}

/// Create the Matter, or verify an existing one is the same creation.
fn ensure_matter(port: &dyn Port, kind: &str, matter_id: &str, state: &Value, cid: &str) -> Res<bool> {
    if !port.matter_exists(matter_id, None)? {
        match port.matter_create(matter_id, &matter_descriptor(kind, matter_id, &format!("{kind} of continuity {cid}"))?, state) {
            Ok(_) => return Ok(true),
            Err(fault) if fault.is("EngineError") => {
                if !port.matter_exists(matter_id, None)? {
                    return Err(fault);
                }
            }
            Err(fault) => return Err(fault),
        }
    }
    verify(kind, matter_id, &port.matter_read(matter_id, None)?.content, state)?;
    Ok(false)
}

/// immutable fields that must agree for an existing Matter to count as the same creation
fn identity(kind: &str) -> &'static [&'static str] {
    match kind {
        "continuity" => &["id", "initial_intention", "pilot_ref", "parent_id", "lineage_id", "generation", "predecessor_id", "journal_ref"],
        _ => &["continuity_id"],
    }
}

fn verify(kind: &str, matter_id: &str, existing: &Value, wanted: &Value) -> Res<()> {
    for key in identity(kind) {
        let (a, b) = (existing.get(*key).unwrap_or(&Value::Null), wanted.get(*key).unwrap_or(&Value::Null));
        if !crate::substrate::jsonschema::py_eq(a, b) {
            return Err(consistency(
                format!("existing {matter_id} contradicts the requested creation on {}", py::repr_str(key)),
                crate::details! {"matter_id": matter_id, "field": key},
            ));
        }
    }
    validate_state(kind, existing)
}
