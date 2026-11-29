/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! continuity.delete: a recoverable multi-Matter operation (code/agentic_core_python/continuity_delete.py). Order: children, parent
//! relation, Structure reference, runtime, mailbox, journal, continuity (the header) LAST. Every step treats "already absent" as an
//! idempotent success; the absence of the header marks completion. A cascade walks a whole tree: acknowledged as long-running.

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::cas::{patch_matter, patch_structure, update_matter};
use crate::substrate::errors::{consistency, refused, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, MatterIds, CONTEXT, STRUCTURE_ID};
use crate::substrate::locks::critical;
use crate::substrate::port::Port;
use crate::substrate::states::structure_reference;
use crate::substrate::{continuity_store, inference_window, py};

pub const CAP: &str = "continuity.delete";
/// The Matter of reading.mark: where each reader has read up to in each conversation.
pub const CURSORS: &str = "reading_cursors";

pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let _keepalive = port.keepalive();
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let cascade = py::truthy(params.get("cascade"));
    let ids = matter_ids(&cid)?;
    // --- #lineage: a continuity that belongs to a chain of successions goes with its whole lineage, or not at all
    if port.matter_exists(&ids.continuity, None)? {
        let head = port.matter_read(&ids.continuity, None)?.content;
        if py::truthy(head.get("successor_id")) || py::truthy(head.get("predecessor_id")) {
            if !cascade {
                return Err(refused(
                    "the continuity belongs to a lineage of successions: delete it with cascade, which removes the whole lineage",
                    crate::details! {"continuity_id": cid, "predecessor_id": head.get("predecessor_id"), "successor_id": head.get("successor_id")},
                ));
            }
            let members = lineage_members(port, &cid, &head)?;
            let mut deleted_members = Vec::new();
            for member in &members {
                deleted_members.push(json!(member)); // newest first; cid last
                delete_one(port, member, true)?;
            }
            let mut result = delete_one(port, &cid, true)?;
            deleted_members.extend(py::list(result.get("deleted_children")));
            result.insert("deleted_children".into(), Value::Array(deleted_members));
            return Ok(result);
        }
    }
    delete_one(port, &cid, cascade)
}

/// Every other member of the lineage, newest generation first.
fn lineage_members(port: &dyn Port, cid: &str, head: &Value) -> Res<Vec<String>> {
    let mut found: Vec<(String, i64)> = Vec::new();
    for link in ["predecessor_id", "successor_id"] {
        let (mut node, mut steps) = (head.clone(), 0);
        while py::truthy(node.get(link)) && steps < 10_000 {
            let next = py::str_of(&node[link]);
            if found.iter().any(|(m, _)| *m == next) || !port.matter_exists(&matter_ids(&next)?.continuity, None)? {
                break;
            }
            node = port.matter_read(&matter_ids(&next)?.continuity, None)?.content;
            let generation = node.get("generation").and_then(py::int_of).unwrap_or(0);
            found.push((next, generation));
            steps += 1;
        }
    }
    found.retain(|(m, _)| m != cid);
    found.sort_by_key(|(_, g)| -g);
    Ok(found.into_iter().map(|(m, _)| m).collect())
}

fn delete_one(port: &dyn Port, cid: &str, cascade: bool) -> Res<Map<String, Value>> {
    let ids = matter_ids(cid)?;
    if !port.matter_exists(&ids.continuity, None)? {
        // fully deleted, or a leftover of an interrupted deletion: finish it, deleted stays false
        clean_cursors(port, cid)?;
        delete_owned(port, cid, &ids)?;
        clean_structure(port, &ids)?;
        return Ok(obj(json!({"continuity_id": cid, "deleted": false, "cascade": cascade, "detached_children": [], "deleted_children": []})));
    }
    let state = port.matter_read(&ids.continuity, None)?.content;
    // the owned bundle must be coherent before anything is removed
    for owned in [&ids.mailbox, &ids.runtime] {
        if port.matter_exists(owned, None)? && port.matter_read(owned, None)?.content.get("continuity_id").and_then(Value::as_str) != Some(cid) {
            return Err(consistency(format!("{owned} does not belong to continuity {cid}"), crate::details! {"matter_id": owned}));
        }
    }
    if state.get("id").and_then(Value::as_str) != Some(cid) {
        return Err(consistency("the continuity Matter carries another identity", crate::details! {"continuity_id": cid}));
    }
    let children = py::list(state.get("children"));
    let parent_id = state.get("parent_id").cloned().unwrap_or(Value::Null);
    let mut detached = Vec::new();
    let mut deleted_children = Vec::new();
    // --- #children -------------------------------------------------------------------
    for child in &children {
        let child_id = py::str_of(child);
        if cascade {
            let result = port.call(&format!("{CONTEXT}/continuity.delete"), &json!({"continuity_id": child, "cascade": true}))?;
            deleted_children.push(child.clone());
            deleted_children.extend(py::list(result.get("deleted_children")));
        } else {
            let child_matter = matter_ids(&child_id)?.continuity;
            if !port.matter_exists(&child_matter, None)? {
                continue;
            }
            patch_matter(port, &child_matter, Some(&child_id), None, &mut |f: &Value| {
                Ok(if f.get("parent_id").and_then(Value::as_str) == Some(cid) { vec![json!({"op": "delete", "path": ["parent_id"]})] } else { vec![] })
            })?;
            detached.push(child.clone());
        }
    }
    // --- #clean_relations --------------------------------------------------------------
    if py::truthy(Some(&parent_id)) {
        let parent = py::str_of(&parent_id);
        let parent_matter = matter_ids(&parent)?.continuity;
        if port.matter_exists(&parent_matter, None)? {
            patch_matter(port, &parent_matter, Some(&parent), None, &mut |f: &Value| {
                Ok(if py::list(f.get("children")).contains(&json!(cid)) {
                    vec![json!({"op": "remove", "path": ["children"], "value": cid})]
                } else {
                    vec![]
                })
            })?;
        }
    }
    clean_structure(port, &ids)?;
    clean_cursors(port, cid)?;
    // --- #delete_owned_state: runtime, mailbox, journal, continuity (the header) last ------------
    delete_owned(port, cid, &ids)?;
    Ok(obj(json!({"continuity_id": cid, "deleted": true, "cascade": cascade, "detached_children": detached, "deleted_children": deleted_children})))
}

fn clean_structure(port: &dyn Port, ids: &MatterIds) -> Res<()> {
    let reference = structure_reference(&ids.continuity);
    match patch_structure(port, STRUCTURE_ID, None, &mut |f: &Value| {
        Ok(if py::list(f.get("items")).contains(&reference) {
            vec![json!({"op": "remove", "path": ["functional", "items"], "value": reference})]
        } else {
            vec![]
        })
    }) {
        Err(fault) if fault.is("NotFound") => Ok(()), // the canonical Structure does not exist: nothing to clean
        other => other.map(|_| ()),
    }
}

/// No reading cursor outlives the conversation it names.
fn clean_cursors(port: &dyn Port, cid: &str) -> Res<()> {
    if !port.matter_exists(CURSORS, None)? {
        return Ok(());
    }
    let result = update_matter(port, CURSORS, Some(CURSORS), Some("reading"), None, &mut |mut state: Value| {
        let cursors = py::list(state.get("cursors"));
        let kept: Vec<Value> = cursors.iter().filter(|c| c.get("lineage_id").and_then(Value::as_str) != Some(cid)).cloned().collect();
        if kept.len() == cursors.len() {
            return Ok((None, 0));
        }
        state["cursors"] = Value::Array(kept);
        Ok((Some(state), 0))
    });
    match result {
        Err(fault) if fault.is("NotFound") => Ok(()), // deleted meanwhile: nothing left to clean
        other => other.map(|_| ()),
    }
}

fn delete_owned(port: &dyn Port, cid: &str, ids: &MatterIds) -> Res<()> {
    // runtime first: pilot.activate and mailbox.send fail on a missing runtime, so no new run can start
    let yielding = || port.yielding();
    let _lock = critical(&[cid], Some(&yielding));
    for matter_id in [&ids.runtime, &ids.mailbox, &ids.journal, &ids.continuity] {
        if port.matter_exists(matter_id, None)? {
            match port.matter_delete(matter_id) {
                Err(fault) if fault.is("NotFound") => {}
                other => other?,
            }
        }
    }
    continuity_store::forget(cid); // the in-memory continuity goes with its Matters
    inference_window::clear(cid); // a reservation never outlives the continuity
    Ok(())
}
