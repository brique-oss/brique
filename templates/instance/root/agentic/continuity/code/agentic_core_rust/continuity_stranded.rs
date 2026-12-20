/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! continuity.stranded: the continuities that cannot go on by themselves (code/agentic_core_python/continuity_stranded.py). It only reads.

use std::collections::HashSet;

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::continuity_store::{self, lock};
use crate::substrate::errors::{consistency, invalid, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, STRUCTURE_ID};
use crate::substrate::port::Port;
use crate::substrate::{liveness, py};

pub const CAP: &str = "continuity.stranded";
const PREFIX: &str = "continuity_";

// <brique:capacity name="continuity.stranded">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let wanted = match params.get("continuity_ids") {
        None | Some(Value::Null) => None,
        Some(Value::Array(list)) => Some(list.iter().map(|c| check_continuity_id(Some(c))).collect::<Res<HashSet<String>>>()?),
        Some(_) => return Err(invalid("continuity_ids must be a list of continuity identifiers", Map::new())),
    };
    // --- #list: the canonical Structure, in its order ------------------------------------------------
    let structure = match port.structure_read(STRUCTURE_ID) {
        Err(f) if f.is("NotFound") => {
            return Err(consistency("the Structure of the continuities does not exist", crate::details! {"structure_id": STRUCTURE_ID}));
        }
        other => other?,
    };
    let mut cids = Vec::new();
    for reference in py::list(structure.functional.get("items")) {
        let matter_id = py::or(reference.get("matter_id"), json!(""));
        let matter_id = py::str_of(&matter_id);
        if let Some(cid) = matter_id.strip_prefix(PREFIX) {
            if wanted.as_ref().map_or(true, |w| w.contains(cid)) {
                cids.push(cid.to_string());
            }
        }
    }
    // --- #examine: one continuity at a time, one that cannot be read does not stop the others ----------
    let (mut stranded, mut reasons, mut skipped) = (Vec::new(), Map::new(), Vec::new());
    for cid in &cids {
        match why(port, cid) {
            Err(f) if f.is_agentic() => skipped.push(json!({"continuity_id": cid, "error": f.message})),
            Err(f) => return Err(f),
            Ok(Some(reason)) => {
                stranded.push(cid.clone());
                reasons.insert(cid.clone(), json!(reason));
            }
            Ok(None) => {}
        }
    }
    Ok(obj(json!({"continuity_ids": stranded, "reasons": reasons, "examined": cids.len(), "skipped": skipped})))
}
// </brique:capacity>

/// Why this continuity needs a run, or None when it does not.
fn why(port: &dyn Port, cid: &str) -> Res<Option<String>> {
    let ids = matter_ids(cid)?;
    let resolved = (|| -> Res<_> {
        let views = port.matter_read_many(&[ids.continuity.clone(), ids.mailbox.clone(), ids.runtime.clone()])?;
        let journal = continuity_store::get(port, cid)?;
        Ok((views, journal))
    })();
    let (views, journal) = match resolved {
        Err(f) if f.is("NotFound") => return Err(consistency("continuity, journal, mailbox or runtime is missing", f.details)),
        other => other?,
    };
    if views[0].content.get("status").and_then(Value::as_str) == Some("archived") {
        return Ok(None);
    }
    let rt = &views[2].content;
    let status = rt.get("status").and_then(Value::as_str).unwrap_or("");
    if status == "suspended" {
        return Ok(None);
    }
    let run_id = rt.get("run_id").cloned().unwrap_or(Value::Null);
    if status == "running" || status == "waiting" {
        return Ok(if liveness::is_alive(port, cid, run_id.as_str()) {
            None
        } else {
            Some(format!("the run {} of a {status} continuity is not alive", py::str_of(&run_id)))
        });
    }
    let entries = crate::substrate::states::entries(&views[1].content)?;
    let j = lock(&journal);
    if entries.iter().any(|e| e.get("status").and_then(Value::as_str) == Some("pending") && j.has(e.get("message_id").and_then(Value::as_str).unwrap_or(""))) {
        return Ok(Some("a message is pending and no run takes it".into()));
    }
    if py::truthy(rt.get("current_message_id")) {
        return Ok(Some("a message was in progress and its run is gone".into()));
    }
    if py::truthy(rt.get("active_wait_groups")) {
        return Ok(Some("a wait group is open and no run holds it".into()));
    }
    Ok(None)
}
