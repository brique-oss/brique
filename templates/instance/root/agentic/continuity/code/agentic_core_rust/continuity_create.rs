/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! continuity.create: a recoverable multi-Matter operation (code/agentic_core_python/continuity_create.py). Order: journal, continuity
//! (the header, which references the journal), mailbox, runtime, parent, Structure. Each step accepts "already realized in the expected
//! state" as an idempotent success and fails with a consistency failure when what exists contradicts the request.

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::cas::{patch_matter, patch_structure};
use crate::substrate::errors::Res;
use crate::substrate::ids::{matter_ids, STRUCTURE_ID};
use crate::substrate::port::Port;
use crate::substrate::states::{structure_reference};
use crate::substrate::py;

pub const CAP: &str = "continuity.create";

// <brique:import name="/root/agentic/continuity/continuity.materialize" signature="capacity" resolution="wrapper_internal">

// <brique:capacity name="continuity.create">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let materialized = port.call("/root/agentic/continuity/continuity.materialize", params)?;
    let cid = py::str_of(&materialized["continuity_id"]);
    let parent_id = materialized["parent_id"].as_str().map(str::to_string);
    let mut created = materialized["created"].as_bool().unwrap_or(false);
    let ids = matter_ids(&cid)?;
    // --- #relate: parent relation, then Structure relation --------------------------
    // <brique:section id="#relate">
    // <brique:section id="#parent_relation">
    if let Some(parent) = &parent_id {
        let marker = json!(cid);
        created = patch_matter(port, &matter_ids(parent)?.continuity, Some(parent), None, &mut |f: &Value| {
            // <brique:section id="#derive_parent_content">
            Ok(if py::list(f.get("children")).contains(&marker) { vec![] } else { vec![json!({"op": "add", "path": ["children"], "value": marker})] })
        })? || created;
    }
    // <brique:section id="#structure_relation">
    let reference = structure_reference(&ids.continuity);
    created = patch_structure(port, STRUCTURE_ID, None, &mut |f: &Value| {
        Ok(if py::list(f.get("items")).contains(&reference) {
            vec![]
        } else {
            vec![json!({"op": "add", "path": ["functional", "items"], "value": reference})]
        })
    })? || created;
    // <brique:section id="#settle">
    Ok(obj(json!({"continuity_id": cid, "created": created})))
}
// </brique:capacity>
