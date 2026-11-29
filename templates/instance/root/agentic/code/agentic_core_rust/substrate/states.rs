/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The state Matters of a continuity and their descriptors (substrate/states.py).

use std::collections::HashSet;

use brique_wrapper::{json, Value};

use super::errors::{Fault, Res};
use super::ids::{now, CONTEXT};
use super::py;

/// schema constraining the content (substance) of each kind of Matter
pub fn data_schema(kind: &str) -> Option<&'static str> {
    Some(match kind {
        "continuity" => "continuity_data",
        "journal" => "message",
        "mailbox" => "mailbox_data",
        "runtime" => "runtime_data",
        "pilot_definition" => "pilot_definition_data",
        "reading" => "reading_data",
        _ => return None,
    })
}

pub fn schema_ref(kind: &str) -> Res<String> {
    data_schema(kind).map(|name| format!("{CONTEXT}/schema/{name}")).ok_or_else(|| Fault::other("KeyError", py::repr_str(kind)))
}

/// Descriptor seed for matter.create: a brique-mode Matter whose substance is one JSON document; the journal is line-framed.
pub fn matter_descriptor(kind: &str, name: &str, description: &str) -> Res<Value> {
    let mut brique = json!({"kind": "matter", "substance_mode": "brique", "substance_type": "text"});
    let mut fmt = "json";
    if kind == "journal" {
        brique["substance_framing"] = json!("lines");
        fmt = "jsonl";
    }
    Ok(json!({
        "brique": brique,
        "objective": {"name": name, "type": kind, "description": description},
        "functional": {"format": fmt, "schema_ref": schema_ref(kind)?},
        "subjective": {},
    }))
}

#[allow(clippy::too_many_arguments)]
pub fn initial_continuity(
    continuity_id: &str,
    pilot_ref: &Value,
    initial_intention: &Value,
    parent_id: Option<&str>,
    current_intention: Option<&Value>,
    lineage_id: Option<&str>,
    generation: i64,
    predecessor_id: Option<&str>,
) -> Value {
    let current = match current_intention {
        None | Some(Value::Null) => initial_intention.clone(),
        Some(v) => v.clone(),
    };
    let mut state = json!({
        "id": continuity_id,
        "created_at": now(),
        "parent_id": parent_id,
        "children": [],
        "initial_intention": initial_intention,
        "current_intention": current,
        "pilot_ref": pilot_ref,
        "status": "active",
        "lineage_id": lineage_id.filter(|l| !l.is_empty()).unwrap_or(continuity_id),
        "generation": generation,
        "journal_ref": {"context": CONTEXT, "matter_id": format!("journal_{continuity_id}")},
    });
    if let Some(predecessor) = predecessor_id {
        state["predecessor_id"] = json!(predecessor);
    }
    state
}

pub fn initial_mailbox(continuity_id: &str) -> Value {
    json!({"continuity_id": continuity_id, "entries": []})
}

pub fn initial_runtime(continuity_id: &str) -> Value {
    json!({"continuity_id": continuity_id, "status": "idle", "run_id": null, "current_message_id": null, "active_wait_groups": []})
}

/// The position of the entry of a message in the entries of a mailbox.
pub fn find_entry_index(entries: &[Value], message_id: &str) -> Option<usize> {
    entries.iter().position(|e| e.get("message_id").and_then(Value::as_str) == Some(message_id))
}

pub fn find_entry(entries: &[Value], message_id: &str) -> Option<Value> {
    find_entry_index(entries, message_id).map(|i| entries[i].clone())
}

pub fn find_message(messages: &[Value], message_id: &str) -> Option<Value> {
    messages.iter().find(|m| m.get("id").and_then(Value::as_str) == Some(message_id)).cloned()
}

/// seq derives exclusively from continuity.messages: 1 when empty, otherwise max(seq) + 1.
pub fn next_seq(messages: &[Value]) -> i64 {
    messages.iter().map(|m| m.get("seq").and_then(py::int_of).unwrap_or(0)).max().map_or(1, |m| m + 1)
}

/// Canonical reference of a continuity inside the continuities Structure.
pub fn structure_reference(matter_id: &str) -> Value {
    json!({"kind": "matter_ref", "context": CONTEXT, "matter_id": matter_id, "role": "continuity"})
}

/// A description when the mailbox ownership state contradicts itself, else None.
pub fn check_mailbox_consistency(mailbox_state: &Value, continuity_id: &str) -> Res<Option<String>> {
    if mailbox_state.get("continuity_id").and_then(Value::as_str) != Some(continuity_id) {
        return Ok(Some("the mailbox does not belong to this continuity".into()));
    }
    let mut seen = HashSet::new();
    for e in py::list(mailbox_state.get("entries")) {
        let id = e.get("message_id").ok_or_else(|| Fault::other("KeyError", "'message_id'"))?;
        let id = py::str_of(id);
        if !seen.insert(id.clone()) {
            return Ok(Some(format!("duplicate entry for message {id}")));
        }
        let status = py::str_of(e.get("status").ok_or_else(|| Fault::other("KeyError", "'status'"))?);
        let owner = py::truthy(e.get("claimed_by"));
        if status == "claimed" && !owner {
            return Ok(Some(format!("claimed entry {id} has no owner")));
        }
        if (status == "pending" || status == "failed") && owner {
            return Ok(Some(format!("{status} entry {id} still has an owner")));
        }
    }
    Ok(None)
}

/// The entries of a mailbox content, as a mutable list.
pub fn entries_mut(content: &mut Value) -> Res<&mut Vec<Value>> {
    content.get_mut("entries").and_then(Value::as_array_mut).ok_or_else(|| Fault::other("KeyError", "'entries'"))
}

pub fn entries(content: &Value) -> Res<Vec<Value>> {
    content.get("entries").and_then(Value::as_array).cloned().ok_or_else(|| Fault::other("KeyError", "'entries'"))
}

/// `content[key]` that must be there.
pub fn field<'a>(content: &'a Value, key: &str) -> Res<&'a Value> {
    content.get(key).ok_or_else(|| Fault::other("KeyError", py::repr_str(key)))
}

pub fn str_field(content: &Value, key: &str) -> Res<String> {
    Ok(py::str_of(field(content, key)?))
}
