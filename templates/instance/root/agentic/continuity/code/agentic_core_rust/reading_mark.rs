/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! reading.mark: move the cursor of a reader on a lineage forward, never back (code/agentic_core_python/reading_mark.py).

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::cas::update;
use crate::substrate::errors::{invalid, not_found, Res};
use crate::substrate::ids::matter_ids;
use crate::substrate::port::Port;
use crate::substrate::py;
use crate::substrate::states::matter_descriptor;

pub const CAP: &str = "reading.mark";
pub const MATTER_ID: &str = "reading_cursors";
pub const DEFAULT_READER: &str = "user:1";

// <brique:import name="/root/agentic/reading_cursors" signature="matter" resolution="engine_external">

// <brique:capacity name="reading.mark">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #validate: nothing is written before the call is well formed -----------------------------------------------
    let lineage = params.get("lineage_id").cloned().unwrap_or(Value::Null);
    let reader = params.get("reader").cloned().unwrap_or(json!(DEFAULT_READER));
    let seq = params.get("seq").cloned().unwrap_or(Value::Null);
    let Some(lineage_id) = lineage.as_str().filter(|l| !l.trim().is_empty()) else {
        return Err(invalid("lineage_id is required", Map::new()));
    };
    if !reader.as_str().is_some_and(|r| !r.trim().is_empty()) {
        return Err(invalid("reader must be a non-empty string", Map::new()));
    }
    if !py::is_int(Some(&seq)) || seq.as_i64().unwrap_or(-1) < 0 {
        return Err(invalid("seq must be a non-negative integer", Map::new()));
    }
    // --- #exists: a cursor never outlives the conversation it names ---------------------------------------------------
    if !port.matter_exists(&matter_ids(lineage_id)?.continuity, None)? {
        return Err(not_found("no such continuity to mark", crate::details! {"continuity_id": lineage}));
    }
    // <brique:section id="#ensure">
    ensure(port)?;
    // <brique:section id="#advance">
    let result = update(port, MATTER_ID, MATTER_ID, "reading", |mut state| {
        let cursors = state.get_mut("cursors").and_then(Value::as_array_mut).ok_or_else(|| crate::substrate::errors::Fault::other("KeyError", "'cursors'"))?;
        let found = cursors.iter().position(|c| c.get("reader") == Some(&reader) && c.get("lineage_id") == Some(&lineage));
        let Some(i) = found else {
            cursors.push(json!({"reader": reader, "lineage_id": lineage, "seq": seq}));
            return Ok((Some(state), json!({"seq": seq, "changed": true})));
        };
        let current = cursors[i]["seq"].clone();
        if current.as_f64().unwrap_or(0.0) >= seq.as_f64().unwrap_or(0.0) {
            return Ok((None, json!({"seq": current, "changed": false}))); // the cursor does not move: nothing is written
        }
        cursors[i]["seq"] = seq.clone();
        Ok((Some(state), json!({"seq": seq, "changed": true})))
    })?;
    let mut out = obj(json!({"lineage_id": lineage, "reader": reader}));
    out.extend(obj(result));
    Ok(out)
}
// </brique:capacity>

fn ensure(port: &dyn Port) -> Res<()> {
    if port.matter_exists(MATTER_ID, None)? {
        return Ok(());
    }
    let descriptor = matter_descriptor("reading", MATTER_ID, "Where each reader has read up to in each conversation.")?;
    match port.matter_create(MATTER_ID, &descriptor, &json!({"cursors": []})) {
        Err(fault) if fault.is("EngineError") => {
            if !port.matter_exists(MATTER_ID, None)? {
                return Err(fault); // not created meanwhile by a concurrent mark
            }
            Ok(())
        }
        other => other.map(|_| ()),
    }
}
