/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! mailbox.send: accept a message for a continuity, commit it to the journal, route it (code/agentic_core_python/mailbox_send.py).

use brique_wrapper::{json, Map, Value};

use crate::substrate::cas::update;
use crate::substrate::continuity_store::{self, lock};
use crate::substrate::controls::parse_control;
use crate::substrate::errors::{consistency, identity_conflict, invalid, refused, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, now, MatterIds, CONTEXT};
use crate::substrate::kinds::HISTORY_ONLY_KINDS;
use crate::substrate::port::Port;
use crate::substrate::schemas::{keys, load_schema};
use crate::substrate::states::{entries, entries_mut, find_entry, find_entry_index};
use crate::substrate::{inference_window, mcp, pilot_ref, py};

pub const CAP: &str = "mailbox.send";

fn kinds() -> Res<Vec<Value>> {
    Ok(py::list(load_schema("message")?.get("functional").and_then(|f| f.get("kind"))))
}

// <brique:import name="/root/agentic/continuity/schema/correlation" signature="schema" resolution="wrapper_internal">
// <brique:import name="/root/agentic/continuity/schema/message" signature="schema" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/mailbox.route" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/runtime/schema/runtime_data" signature="schema" resolution="wrapper_internal">

// <brique:capacity name="mailbox.send">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    // <brique:section id="#resolve_state">
    let ids = matter_ids(&cid)?;
    // <brique:section id="#prepare">
    // <brique:section id="#validate">
    let message = normalize(params.get("message"), &cid)?;
    let mid = py::str_of(&message["id"]);

    // --- #resolve_state: the four Matters must exist ------------------------------------------------------------------
    let resolved = (|| -> Res<_> {
        let views = port.matter_read_many(&[ids.continuity.clone(), ids.mailbox.clone(), ids.runtime.clone()])?;
        let journal = continuity_store::get(port, &cid)?;
        Ok((views, journal))
    })();
    let (views, journal) = match resolved {
        Err(fault) if fault.is("NotFound") => return Err(consistency("continuity, journal, mailbox or runtime is missing", fault.details)),
        other => other?,
    };
    let (cont, mbx, rt) = (&views[0].content, &views[1].content, &views[2].content);
    let in_journal = accepted(&lock(&journal), &mid)?;
    let entry = find_entry(&entries(mbx)?, &mid);

    // --- #redirect: a continuity that has a successor no longer receives anything ---------------------------------------
    if let Some(successor) = cont.get("successor_id").filter(|s| py::truthy(Some(s))) {
        return forward(port, &message, &py::str_of(successor), in_journal.is_some() && entry.is_none());
    }

    // --- #identity: the same id is the same message only when its content is the same ---------------------------------
    // <brique:section id="#idempotency">
    let fingerprint = fingerprint_of(&message);
    let known = match (&in_journal, &entry) {
        (Some(found), _) => Some(Value::from(fingerprint_of(found))),
        (None, Some(e)) => e.get("message_fingerprint").cloned().filter(|f| !f.is_null()),
        _ => None,
    };
    if known.is_some_and(|k| k != Value::from(fingerprint.clone())) {
        return Err(identity_conflict(
            "this message id was already used for a message with another content",
            crate::details! {"message_id": mid},
        ));
    }

    // --- #idempotency ---------------------------------------------------------------------------------------------------
    if in_journal.is_some() && entry.is_none() {
        return Err(refused("message id was accepted and consumed; reinsertion is forbidden", crate::details! {"message_id": mid}));
    }
    if in_journal.is_some() && entry.is_some() {
        // accepted message still active: the post-commit routing is completed (idempotently)
        return port.call("/root/agentic/mailbox/mailbox.route", &json!({"continuity_id": cid, "message_id": mid}));
    }

    // --- #classify + reservation (pre-commit) ---------------------------------------------------------------------------
    // <brique:section id="#persist">
    // <brique:section id="#classify">
    let priority = match &entry {
        Some(e) => py::str_of(&e["priority"]),
        None => classify(&message, rt)?,
    };
    // <brique:section id="#enqueue">
    reserve(port, &cid, &ids, &mid, &priority, &fingerprint)?;

    // --- #append: the semantic commit point -----------------------------------------------------------------------------
    // <brique:section id="#append">
    let opens = priority == "normal" && message["kind"] == "user" && opens_window(cont, rt);
    let stored = if opens { append_opening(port, &cid, &message)? } else { append(port, &cid, &message)? };
    // a succession may have switched the routing between the checks above and the commit: forward, never strand
    let successor = port.matter_read(&ids.continuity, None)?.content.get("successor_id").cloned();
    if let Some(successor) = successor.filter(|s| py::truthy(Some(s))) {
        let result = forward(port, &stored, &py::str_of(&successor), false)?;
        consume(port, &cid, &ids, &mid)?;
        return Ok(result);
    }

    // --- #route (post-commit, idempotent) -------------------------------------------------------------------------------
    port.call("/root/agentic/mailbox/mailbox.route", &json!({"continuity_id": cid, "message_id": mid}))
}
// </brique:capacity>

/// Hand the message to the successor, following the chain to the active continuity of the lineage.
fn forward(port: &dyn Port, message: &Value, successor_id: &str, consumed_here: bool) -> Res<Map<String, Value>> {
    let mid = py::str_of(&message["id"]);
    if consumed_here {
        let successor = continuity_store::get(port, successor_id)?;
        if !lock(&successor).has(&mid) {
            return Err(refused("message id was accepted and consumed; reinsertion is forbidden", crate::details! {"message_id": mid}));
        }
    }
    let forwarded: Map<String, Value> =
        message.as_object().into_iter().flatten().filter(|(k, _)| k.as_str() != "seq" && k.as_str() != "to").map(|(k, v)| (k.clone(), v.clone())).collect();
    let mut result = port.call(&format!("{CONTEXT}/mailbox/mailbox.send"), &json!({"continuity_id": successor_id, "message": forwarded}))?;
    let redirected = match result.get("redirected_to") {
        Some(r) if py::truthy(Some(r)) => r.clone(),
        _ => result.get("continuity_id").cloned().unwrap_or(json!(successor_id)), // deepest hop wins
    };
    result.insert("redirected_to".into(), redirected);
    Ok(result)
}

/// The message already accepted in the journal under this id, or None. A follow-up line that carries the id is a contradiction.
pub(crate) fn accepted(journal: &continuity_store::Continuity, message_id: &str) -> Res<Option<Value>> {
    if !journal.has(message_id) {
        return Ok(None);
    }
    match journal.message(message_id) {
        Some(found) => Ok(Some(found)),
        None => Err(consistency("the message id is already used by a follow-up line of the journal", crate::details! {"message_id": message_id})),
    }
}

fn normalize(raw: Option<&Value>, cid: &str) -> Res<Value> {
    let Some(raw @ Value::Object(_)) = raw else { return Err(invalid("message must be an object", Map::new())) };
    let Some(mid) = raw.get("id").and_then(Value::as_str).filter(|m| !m.trim().is_empty()) else {
        return Err(invalid("message.id is required", Map::new()));
    };
    let kinds = kinds()?;
    let kind = raw.get("kind").cloned().unwrap_or(Value::Null);
    if !crate::substrate::jsonschema::py_in(&kind, &kinds) {
        return Err(invalid(format!("message.kind must be one of {}", py::repr_of(&Value::Array(kinds))), Map::new()));
    }
    if crate::substrate::kinds::has(HISTORY_ONLY_KINDS, kind.as_str()) {
        return Err(invalid(
            format!("message.kind {} is history only: it is recorded by agentic_core, never sent", py::repr_of(&kind)),
            crate::details! {"history_only": HISTORY_ONLY_KINDS},
        ));
    }
    if raw.get("content").map_or(true, Value::is_null) {
        return Err(invalid("message.content is required", Map::new()));
    }
    if !py::truthy(raw.get("from")) {
        return Err(invalid("message.from must be explicit before persistence", Map::new()));
    }
    let to = py::or(raw.get("to"), json!(cid));
    if to != json!(cid) {
        return Err(invalid("message.to must designate the target continuity", crate::details! {"to": to, "continuity_id": cid}));
    }
    let correlation = py::or(raw.get("correlation"), json!({}));
    let allowed = keys("correlation")?;
    if !correlation.as_object().is_some_and(|c| c.keys().all(|k| allowed.contains(k))) {
        return Err(invalid("message.correlation has unknown keys", crate::details! {"allowed": allowed}));
    }
    if kind.as_str() == Some("control") {
        parse_control(raw.get("content"))?;
    }
    // a caller-provided seq is never authoritative; the content is written as is, whatever its size
    Ok(json!({"id": mid.trim(), "from": raw["from"], "to": cid, "kind": kind, "content": raw["content"],
        "created_at": if py::truthy(raw.get("created_at")) { raw["created_at"].clone() } else { json!(now()) }, "correlation": correlation}))
}

/// The unique active wait group with an unresolved expected item matching the message correlation.
pub(crate) fn matching_group(runtime_state: &Value, message: &Value) -> Res<Option<usize>> {
    let correlation = py::obj(message.get("correlation"));
    let mut matches = Vec::new();
    for (index, group) in py::list(runtime_state.get("active_wait_groups")).iter().enumerate() {
        if group.get("status").and_then(Value::as_str) != Some("waiting") {
            continue;
        }
        let received: Vec<Value> = py::list(group.get("received")).iter().map(|r| r.get("expected_ref").cloned().unwrap_or(Value::Null)).collect();
        let mut hits = 0;
        for item in py::list(group.get("expected")) {
            let wanted = py::obj(item.get("correlation"));
            if received.contains(item.get("ref").unwrap_or(&Value::Null)) || wanted.is_empty() {
                continue;
            }
            if wanted.iter().all(|(k, v)| correlation.get(k).unwrap_or(&Value::Null) == v) {
                hits += 1;
            }
        }
        if hits > 1 {
            return Err(invalid(
                "correlation matches several expected items of one wait group",
                crate::details! {"wait_group_id": group.get("id")},
            ));
        }
        if hits == 1 {
            matches.push(index);
        }
    }
    if matches.len() > 1 {
        return Err(invalid("correlation matches more than one active wait group", Map::new()));
    }
    Ok(matches.first().copied())
}

fn classify(message: &Value, runtime_state: &Value) -> Res<String> {
    if message["kind"] == "control" {
        return Ok("control".into());
    }
    Ok(if matching_group(runtime_state, message)?.is_some() { "expected" } else { "normal" }.into())
}

/// What a message is, apart from what the system gives it: from, kind, content and correlation, as canonical JSON.
pub fn fingerprint_of(message: &Value) -> String {
    let canonical = py::canonical(&json!({"from": message.get("from"), "kind": message.get("kind"), "content": message.get("content"),
        "correlation": py::or(message.get("correlation"), json!({}))}));
    format!("sha256:{}", py::sha256_hex(canonical.as_bytes()))
}

fn reserve(port: &dyn Port, cid: &str, ids: &MatterIds, message_id: &str, priority: &str, fingerprint: &str) -> Res<()> {
    update(port, &ids.mailbox, cid, "mailbox", |mut f| {
        let list = entries_mut(&mut f)?;
        if find_entry_index(list, message_id).is_some() {
            return Ok((None, ()));
        }
        list.push(json!({"message_id": message_id, "priority": priority, "status": "pending", "message_fingerprint": fingerprint}));
        Ok((Some(f), ()))
    })
}

/// A user request opens the window when the run can absorb it. A native tool turn must receive its results first.
fn opens_window(header: &Value, runtime_state: &Value) -> bool {
    !pilot_ref::is_capacity(header.get("pilot_ref").unwrap_or(&Value::Null))
        && matches!(runtime_state.get("status").and_then(Value::as_str), Some("running" | "waiting"))
        && !mcp::tool_turn_open(&py::list(runtime_state.get("active_wait_groups")))
}

/// The semantic commit point: one line appended to the journal. While an inference holds the window the append waits its turn, with
/// a `running` acknowledgement so that the caller does not expire.
fn append(port: &dyn Port, cid: &str, message: &Value) -> Res<Value> {
    let _keepalive = inference_window::closed_for(cid).then(|| port.keepalive());
    Ok(continuity_store::append(port, cid, std::slice::from_ref(message))?.remove(0))
}

/// The append of a user request for a working run: written inside the window it opens, then reserved for the run that absorbs it.
fn append_opening(port: &dyn Port, cid: &str, message: &Value) -> Res<Value> {
    let _keepalive = inference_window::closed_for(cid).then(|| port.keepalive());
    let yielding = || port.yielding();
    let mut window = inference_window::hold(cid, &[], Some(&yielding));
    let stored = continuity_store::append(port, cid, std::slice::from_ref(message))?.remove(0);
    window.reserve([py::str_of(&message["id"])]);
    Ok(stored)
}

pub(crate) fn consume(port: &dyn Port, cid: &str, ids: &MatterIds, message_id: &str) -> Res<()> {
    update(port, &ids.mailbox, cid, "mailbox", |mut f| {
        let list = entries_mut(&mut f)?;
        if find_entry_index(list, message_id).is_none() {
            return Ok((None, ()));
        }
        list.retain(|x| x.get("message_id").and_then(Value::as_str) != Some(message_id));
        Ok((Some(f), ()))
    })
}
