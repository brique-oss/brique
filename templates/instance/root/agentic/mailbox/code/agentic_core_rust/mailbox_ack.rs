/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! mailbox.ack: the claiming run removes the entry of a message it treated (code/agentic_core_python/mailbox_ack.py).

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::cas::update;
use crate::substrate::errors::{consistency, invalid, not_found, refused, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids};
use crate::substrate::port::Port;
use crate::substrate::py;
use crate::substrate::states::{entries_mut, find_entry};

pub const CAP: &str = "mailbox.ack";

// <brique:capacity name="mailbox.ack">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let (message_id, run_id) = (params.get("message_id").cloned().unwrap_or(Value::Null), params.get("run_id").cloned().unwrap_or(Value::Null));
    if !py::truthy(Some(&message_id)) || !py::truthy(Some(&run_id)) {
        return Err(invalid("message_id and run_id are required", Map::new()));
    }
    // <brique:section id="#resolve_state">
    let ids = matter_ids(&cid)?;
    let mid = py::str_of(&message_id);
    update(port, &ids.mailbox, &cid, "mailbox", |mut f| {
        if f.get("continuity_id").and_then(Value::as_str) != Some(cid.as_str()) {
            return Err(consistency("the mailbox does not belong to this continuity", crate::details! {"continuity_id": cid}));
        }
        let list = entries_mut(&mut f)?;
        // <brique:section id="#locate">
        let Some(entry) = find_entry(list, &mid) else {
            return Err(not_found("no mailbox entry for this message", crate::details! {"message_id": message_id}));
        };
        // <brique:section id="#authorize">
        if entry.get("status").and_then(Value::as_str) != Some("claimed") {
            return Err(refused("a pending entry cannot be acknowledged; it must be claimed first", crate::details! {"message_id": message_id}));
        }
        if entry.get("claimed_by") != Some(&run_id) {
            return Err(refused("only the claiming run may acknowledge", crate::details! {"message_id": message_id, "run_id": run_id}));
        }
        // <brique:section id="#remove_entry">
        list.retain(|e| e.get("message_id").and_then(Value::as_str) != Some(mid.as_str()));
        Ok((Some(f), true))
    })?;
    Ok(obj(json!({"continuity_id": cid, "message_id": message_id, "acknowledged": true})))
}
// </brique:capacity>
