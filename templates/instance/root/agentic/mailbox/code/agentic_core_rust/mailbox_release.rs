/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! mailbox.release: the claiming run gives an entry back, pending again or parked after its attempts (mailbox_release.py).

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::cas::update;
use crate::substrate::errors::{consistency, invalid, not_found, refused, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids};
use crate::substrate::port::Port;
use crate::substrate::py;
use crate::substrate::states::{entries_mut, find_entry_index};

pub const CAP: &str = "mailbox.release";
/// a message whose treatment failed this many times is parked
pub const MAX_ATTEMPTS: i64 = 3;

// <brique:capacity name="mailbox.release">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let (message_id, run_id) = (params.get("message_id").cloned().unwrap_or(Value::Null), params.get("run_id").cloned().unwrap_or(Value::Null));
    if !py::truthy(Some(&message_id)) || !py::truthy(Some(&run_id)) {
        return Err(invalid("message_id and run_id are required", Map::new()));
    }
    let failed = params.get("failed").cloned().unwrap_or(Value::Null);
    if !failed.is_null() && !failed.is_boolean() {
        return Err(invalid("failed must be a boolean", Map::new()));
    }
    let failed = failed == Value::Bool(true);
    // <brique:section id="#resolve_state">
    let ids = matter_ids(&cid)?;
    let mid = py::str_of(&message_id);
    // <brique:section id="#release_claim">
    // <brique:section id="#preserve_effects">
    let (attempts, parked) = update(port, &ids.mailbox, &cid, "mailbox", |mut f| {
        if f.get("continuity_id").and_then(Value::as_str) != Some(cid.as_str()) {
            return Err(consistency("the mailbox does not belong to this continuity", crate::details! {"continuity_id": cid}));
        }
        let list = entries_mut(&mut f)?;
        // <brique:section id="#locate">
        let Some(i) = find_entry_index(list, &mid) else {
            return Err(not_found("no mailbox entry for this message", crate::details! {"message_id": message_id}));
        };
        let entry = &mut list[i];
        // <brique:section id="#authorize">
        match entry.get("status").and_then(Value::as_str) {
            Some("failed") => return Err(refused("a parked entry is not released again", crate::details! {"message_id": message_id})),
            Some("claimed") => {}
            _ => return Err(refused("a pending entry cannot be released", crate::details! {"message_id": message_id})),
        }
        if entry.get("claimed_by") != Some(&run_id) {
            return Err(refused("only the claiming run may release", crate::details! {"message_id": message_id, "run_id": run_id}));
        }
        let previous = entry.get("attempts").and_then(py::int_of).unwrap_or(0);
        if failed {
            entry["attempts"] = json!(previous + 1);
        }
        let attempts = entry.get("attempts").and_then(py::int_of).unwrap_or(0);
        let parked = failed && attempts >= MAX_ATTEMPTS;
        entry["status"] = json!(if parked { "failed" } else { "pending" });
        if let Some(o) = entry.as_object_mut() {
            o.shift_remove("claimed_by"); // neither pending nor parked keeps an owner
        }
        Ok((Some(f), (attempts, parked)))
    })?;
    Ok(obj(json!({"continuity_id": cid, "message_id": message_id, "released": true, "attempts": attempts, "parked": parked})))
}
// </brique:capacity>
