/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! mailbox.read: the owning run claims the oldest pending entry of a priority (code/agentic_core_python/mailbox_read.py).

use brique_wrapper::{json, Map, Value};

use crate::substrate::cas::update;
use crate::substrate::continuity_store::{self, lock};
use crate::substrate::errors::{consistency, invalid, refused, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids};
use crate::substrate::port::Port;
use crate::substrate::py;
use crate::substrate::states::{check_mailbox_consistency, entries, entries_mut};

pub const CAP: &str = "mailbox.read";

fn empty(cid: &str, priority: &Value) -> Map<String, Value> {
    obj(json!({"continuity_id": cid, "message_id": null, "priority": priority, "seq": null, "status": "empty", "claimed_by": null}))
}

pub fn obj(value: Value) -> Map<String, Value> {
    value.as_object().cloned().unwrap_or_default()
}

// <brique:capacity name="mailbox.read">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let run_id = params.get("run_id").cloned().unwrap_or(Value::Null);
    let priority = params.get("priority").cloned().unwrap_or(Value::Null);
    if !matches!(priority.as_str(), Some("normal" | "control")) {
        return Err(invalid("priority must be normal or control; expected entries are never read", Map::new()));
    }
    if !py::truthy(Some(&run_id)) {
        return Err(invalid("run_id is required", Map::new()));
    }
    let kind = params.get("kind").cloned().unwrap_or(Value::Null);
    if !kind.is_null() && kind.as_str() != Some("user") {
        return Err(invalid("kind accepts only user: the absorption read", Map::new()));
    }
    if !kind.is_null() && priority.as_str() != Some("normal") {
        return Err(invalid("kind user is a read of normal entries", Map::new()));
    }
    // <brique:section id="#resolve_state">
    let ids = matter_ids(&cid)?;
    // --- #authorize: only the current owner of the continuity may claim ---------------
    // <brique:section id="#authorize">
    let resolved = (|| -> Res<_> {
        let views = port.matter_read_many(&[ids.runtime.clone(), ids.mailbox.clone()])?;
        let journal = continuity_store::get(port, &cid)?;
        Ok((views[0].content.clone(), views[1].content.clone(), journal))
    })();
    let (runtime_state, mailbox_state, journal) = match resolved {
        Err(fault) if fault.is("NotFound") => {
            return Err(consistency("continuity, journal, mailbox or runtime is missing", fault.details));
        }
        other => other?,
    };
    if let Some(problem) = check_mailbox_consistency(&mailbox_state, &cid)? {
        return Err(consistency(problem, crate::details! {"continuity_id": cid}));
    }
    if runtime_state.get("run_id") != Some(&run_id) || !matches!(runtime_state.get("status").and_then(Value::as_str), Some("running" | "waiting")) {
        return Err(refused("run_id is not the current owner of the continuity", crate::details! {"continuity_id": cid, "run_id": run_id}));
    }
    // <brique:section id="#eligible_entries">
    let wanted = |e: &Value| -> bool {
        let j = lock(&journal);
        let mid = e.get("message_id").and_then(Value::as_str).unwrap_or("");
        e.get("status").and_then(Value::as_str) == Some("pending")
            && e.get("priority") == Some(&priority)
            && j.has(mid)
            && (kind.is_null() || j.kind_of(mid).as_deref() == kind.as_str())
    };
    if !entries(&mailbox_state)?.iter().any(wanted) {
        return Ok(empty(&cid, &priority));
    }
    // --- #select + #claim: one mailbox write guarded by expected_revision ------------------
    let seq_of = |mid: &str| lock(&journal).seq_of(mid);
    // <brique:section id="#select">
    // <brique:section id="#claim">
    let entry = update(port, &ids.mailbox, &cid, "mailbox", |mut f| {
        let list = entries_mut(&mut f)?;
        let mut best: Option<(usize, Option<i64>)> = None;
        for (i, e) in list.iter().enumerate() {
            if wanted(e) {
                // <brique:section id="#priority_order">
                let seq = seq_of(e.get("message_id").and_then(Value::as_str).unwrap_or(""));
                if best.as_ref().map_or(true, |(_, s)| seq < *s) {
                    best = Some((i, seq));
                }
            }
        }
        let Some((i, _)) = best else { return Ok((None, None)) };
        list[i]["status"] = json!("claimed");
        list[i]["claimed_by"] = run_id.clone();
        let entry = list[i].clone();
        Ok((Some(f), Some(entry)))
    })?;
    let Some(entry) = entry else { return Ok(empty(&cid, &priority)) };
    let mid = entry["message_id"].clone();
    // <brique:section id="#return_message_ref">
    Ok(obj(json!({"continuity_id": cid, "message_id": mid, "priority": priority, "seq": seq_of(mid.as_str().unwrap_or("")),
        "status": "claimed", "claimed_by": run_id})))
}
// </brique:capacity>
