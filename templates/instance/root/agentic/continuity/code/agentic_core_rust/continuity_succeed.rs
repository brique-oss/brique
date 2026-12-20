/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! continuity.succeed: a continuity hands over to its successor (code/agentic_core_python/continuity_succeed.py). Order: successor,
//! summary, routing switch, transfer, parent, archive. successor_id is set BEFORE the transfer, so no message can be stranded; the
//! archive status is the last write and the commit point. Several steps and a transfer: acknowledged as long-running.

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::cas::{patch_matter, update};
use crate::substrate::continuity_store::{self, lock};
use crate::substrate::errors::{consistency, invalid, not_found, refused, Fault, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, MatterIds, CONTEXT};
use crate::substrate::journal::append_trace;
use crate::substrate::ledger::{build_ledger, with_ledger};
use crate::substrate::port::Port;
use crate::substrate::py;
use crate::substrate::states::{entries_mut, field, find_entry_index};

pub const CAP: &str = "continuity.succeed";
/// sweeps of the source mailbox: a message may still arrive while the transfer runs
const MAX_TRANSFER_SWEEPS: usize = 5;

pub fn successor_of(lineage_id: &str, generation: i64) -> String {
    format!("{lineage_id}_g{}", generation + 1)
}

// <brique:import name="/root/agentic/mailbox/mailbox.send" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/schema/mailbox_data" signature="schema" resolution="wrapper_internal">

// <brique:capacity name="continuity.succeed">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let _keepalive = port.keepalive();
    // --- #validate -----------------------------------------------------------------
    // <brique:section id="#validate">
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let summary = params.get("summary").cloned().unwrap_or(Value::Null);
    if summary.is_null() || summary.as_str().is_some_and(|s| s.trim().is_empty()) || summary == json!({}) {
        return Err(invalid("summary is required", Map::new()));
    }
    let run_id = params.get("run_id").cloned().unwrap_or(Value::Null);
    let ids = matter_ids(&cid)?;
    let read = (|| -> Res<_> { Ok((port.matter_read(&ids.continuity, None)?.content, port.matter_read(&ids.runtime, None)?.content)) })();
    let (source, rt) = match read {
        Err(f) if f.is("NotFound") => return Err(not_found("the continuity does not exist", crate::details! {"continuity_id": cid})),
        other => other?,
    };
    if py::truthy(rt.get("active_wait_groups")) {
        return Err(refused("a continuity with an active wait group cannot succeed", crate::details! {"continuity_id": cid}));
    }
    let status = field(&rt, "status")?.clone();
    if run_id.is_null() && status != "idle" {
        return Err(refused("only an idle continuity can succeed, or the run that owns it", crate::details! {"continuity_id": cid, "status": status}));
    }
    if !run_id.is_null() && rt.get("run_id") != Some(&run_id) {
        return Err(refused("only the run that owns the continuity may make it succeed", crate::details! {"continuity_id": cid, "run_id": run_id}));
    }
    let lineage_id = py::str_of(field(&source, "lineage_id")?);
    let generation = py::int_of(field(&source, "generation")?).ok_or_else(|| Fault::bug("generation is not an integer"))?;
    let successor_id = match source.get("successor_id") {
        Some(s) if py::truthy(Some(s)) => py::str_of(s),
        _ => successor_of(&lineage_id, generation),
    };
    if source.get("status").and_then(Value::as_str) == Some("archived") && py::truthy(source.get("successor_id")) {
        return Ok(obj(json!({"continuity_id": cid, "successor_id": successor_id, "archived": true, "transferred": []}))); // idempotent retry
    }
    // --- #create_successor -----------------------------------------------------------
    // <brique:section id="#create_successor">
    port.call(
        &format!("{CONTEXT}/continuity/continuity.create"),
        &json!({"continuity_id": successor_id, "pilot_ref": field(&source, "pilot_ref")?, "initial_intention": field(&source, "initial_intention")?,
            "current_intention": field(&source, "current_intention")?, "parent_id": source.get("parent_id"),
            "predecessor_id": cid, "lineage_id": lineage_id, "generation": generation + 1}),
    )?;
    check_successor(port, &successor_id, &cid, &lineage_id, generation + 1)?;
    // --- #summary: the first message of the successor, a fact of its history, never a stimulus ----------
    // <brique:section id="#record_summary">
    let thread = lock(&continuity_store::get(port, &cid)?).thread().to_vec();
    let summary = with_ledger(&summary, &build_ledger(&thread));
    append_trace(port, &successor_id, "summary", summary, None, None, Some(&format!("summary_{successor_id}")), Some(&format!("continuity:{cid}")))?;
    // --- #switch_routing: from here mailbox.send redirects to the successor ----------------------
    // <brique:section id="#switch_routing">
    update(port, &ids.continuity, &cid, "continuity", |mut f| {
        let current = f.get("successor_id").cloned().unwrap_or(Value::Null);
        if !current.is_null() && current != json!(successor_id) {
            return Err(consistency("the continuity already has another successor", crate::details! {"successor_id": current}));
        }
        if current == json!(successor_id) {
            return Ok((None, ()));
        }
        f["successor_id"] = json!(successor_id);
        Ok((Some(f), ()))
    })?;
    // --- #transfer: pending messages, in seq order, identifiers preserved (idempotent) ---------------
    // <brique:section id="#transfer_pending">
    let mut transferred = Vec::new();
    for _ in 0..MAX_TRANSFER_SWEEPS as i64 {
        let batch = pending_in_order(port, &cid, &ids)?;
        if batch.is_empty() {
            break;
        }
        for message in batch {
            transfer(port, &cid, &successor_id, &ids, &message)?;
            transferred.push(message["id"].clone());
        }
    }
    // --- #parent: the parent now sees the active continuity of the lineage ------------------------------
    // <brique:section id="#relink_parent">
    let parent_id = source.get("parent_id").cloned().unwrap_or(Value::Null);
    if !parent_id.is_null() {
        let parent = py::str_of(&parent_id);
        let parent_matter = matter_ids(&parent)?.continuity;
        if port.matter_exists(&parent_matter, None)? {
            patch_matter(port, &parent_matter, Some(&parent), None, &mut |f: &Value| {
                let children = py::list(f.get("children"));
                let mut out = Vec::new();
                if children.contains(&json!(cid)) {
                    out.push(json!({"op": "remove", "path": ["children"], "value": cid}));
                }
                if !children.contains(&json!(successor_id)) {
                    out.push(json!({"op": "add", "path": ["children"], "value": successor_id}));
                }
                Ok(out)
            })?;
        }
    }
    // --- #archive: the commit point -----------------------------------------------------------------
    // <brique:section id="#archive">
    update(port, &ids.continuity, &cid, "continuity", |mut f| {
        if f.get("status").and_then(Value::as_str) == Some("archived") {
            return Ok((None, ()));
        }
        f["status"] = json!("archived");
        Ok((Some(f), ()))
    })?;
    Ok(obj(json!({"continuity_id": cid, "successor_id": successor_id, "archived": true, "transferred": transferred})))
}
// </brique:capacity>

fn check_successor(port: &dyn Port, successor_id: &str, predecessor_id: &str, lineage_id: &str, generation: i64) -> Res<()> {
    let state = port.matter_read(&matter_ids(successor_id)?.continuity, None)?.content;
    if state.get("predecessor_id").and_then(Value::as_str) != Some(predecessor_id)
        || state.get("lineage_id").and_then(Value::as_str) != Some(lineage_id)
        || state.get("generation").and_then(Value::as_f64) != Some(generation as f64)
    {
        return Err(consistency("an existing continuity contradicts the planned successor", crate::details! {"successor_id": successor_id}));
    }
    Ok(())
}

fn pending_in_order(port: &dyn Port, cid: &str, ids: &MatterIds) -> Res<Vec<Value>> {
    let mailbox = port.matter_read(&ids.mailbox, None)?.content;
    let journal = continuity_store::get(port, cid)?; // a stimulus is always retained in full
    let j = lock(&journal);
    let mut out = Vec::new();
    for entry in crate::substrate::states::entries(&mailbox)? {
        if entry.get("status").and_then(Value::as_str) != Some("pending") {
            continue;
        }
        if let Some(message) = j.message(entry.get("message_id").and_then(Value::as_str).unwrap_or("")) {
            out.push(message); // a reservation not yet appended is forwarded by mailbox.send itself
        }
    }
    out.sort_by_key(|m| m.get("seq").and_then(py::int_of).unwrap_or(0));
    Ok(out)
}

fn transfer(port: &dyn Port, cid: &str, successor_id: &str, ids: &MatterIds, message: &Value) -> Res<()> {
    let sent = port.call(
        &format!("{CONTEXT}/mailbox/mailbox.send"),
        &json!({"continuity_id": successor_id, "message": {"id": message["id"], "from": message["from"], "to": successor_id,
            "kind": message["kind"], "content": message["content"], "correlation": py::or(message.get("correlation"), json!({}))}}),
    );
    match sent {
        Err(f) if f.is("Refused") => {} // already transferred and consumed there: a retry completes the source side
        other => {
            other?;
        }
    }
    let mid = py::str_of(&message["id"]);
    update(port, &ids.mailbox, cid, "mailbox", |mut f| {
        let list = entries_mut(&mut f)?;
        if find_entry_index(list, &mid).is_none() {
            return Ok((None, ()));
        }
        list.retain(|e| e.get("message_id").and_then(Value::as_str) != Some(mid.as_str()));
        Ok((Some(f), ()))
    })
}
