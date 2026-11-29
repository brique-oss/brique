/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! mailbox.send: accept a message for a continuity, commit it to the journal, route it (code/agentic_core_python/mailbox_send.py).

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::cas::{update, update_matter};
use crate::substrate::continuity_store::{self, lock};
use crate::substrate::controls::{apply_when_not_running, parse_control, APPLIED, DELETED};
use crate::substrate::errors::{consistency, identity_conflict, invalid, refused, Fault, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, now, MatterIds, CONTEXT};
use crate::substrate::journal::trace;
use crate::substrate::kinds::HISTORY_ONLY_KINDS;
use crate::substrate::locks::critical;
use crate::substrate::port::{wake_attempts, Port};
use crate::substrate::schemas::{keys, load_schema};
use crate::substrate::states::{entries, entries_mut, find_entry, find_entry_index};
use crate::substrate::{inference_window, liveness, pilot_ref, py};

pub const CAP: &str = "mailbox.send";

fn kinds() -> Res<Vec<Value>> {
    Ok(py::list(load_schema("message")?.get("functional").and_then(|f| f.get("kind"))))
}

pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let ids = matter_ids(&cid)?;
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
    if let (Some(found), Some(e)) = (&in_journal, &entry) {
        // accepted message still active: the post-commit routing is completed (idempotently)
        return route(port, &cid, &ids, found, &py::str_of(&e["priority"]));
    }

    // --- #classify + reservation (pre-commit) ---------------------------------------------------------------------------
    let priority = match &entry {
        Some(e) => py::str_of(&e["priority"]),
        None => classify(&message, rt)?,
    };
    reserve(port, &cid, &ids, &mid, &priority, &fingerprint)?;

    // --- #append: the semantic commit point -----------------------------------------------------------------------------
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
    route(port, &cid, &ids, &stored, &priority)
}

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
    let mut result = port.call(&format!("{CONTEXT}/mailbox.send"), &json!({"continuity_id": successor_id, "message": forwarded}))?;
    let redirected = match result.get("redirected_to") {
        Some(r) if py::truthy(Some(r)) => r.clone(),
        _ => result.get("continuity_id").cloned().unwrap_or(json!(successor_id)), // deepest hop wins
    };
    result.insert("redirected_to".into(), redirected);
    Ok(result)
}

/// The message already accepted in the journal under this id, or None. A follow-up line that carries the id is a contradiction.
fn accepted(journal: &continuity_store::Continuity, message_id: &str) -> Res<Option<Value>> {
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
fn matching_group(runtime_state: &Value, message: &Value) -> Res<Option<usize>> {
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

/// A user request opens the inference window when a run of a pilot_definition (not a Capacity pilot) is working or waiting.
fn opens_window(header: &Value, runtime_state: &Value) -> bool {
    !pilot_ref::is_capacity(header.get("pilot_ref").unwrap_or(&Value::Null))
        && matches!(runtime_state.get("status").and_then(Value::as_str), Some("running" | "waiting"))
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

fn route(port: &dyn Port, cid: &str, ids: &MatterIds, message: &Value, priority: &str) -> Res<Map<String, Value>> {
    let mut out = obj(json!({"continuity_id": cid, "message_id": message["id"], "seq": message["seq"], "priority": priority,
        "status": "pending", "claimed_by": null, "wait_group_id": null, "wake": false, "redirected_to": null}));
    if priority == "expected" {
        route_expected(port, cid, ids, message, &mut out)?;
    } else if priority == "control" {
        route_control(port, cid, ids, message, &mut out)?;
    }
    let normal = out["priority"] == "normal";
    if normal && message["kind"] == "capacity_response" && is_late_member(port, cid, message)? {
        consume(port, cid, ids, &py::str_of(&message["id"]))?;
        out.insert("status".into(), json!("consumed"));
        return Ok(out);
    }
    // A control that could not be applied now stays pending: if its run is dead nobody would reach its safe point, so the
    // continuity is woken to be taken over. A live run is only told.
    let control_waits = out["priority"] == "control" && matches!(out["status"].as_str(), Some("consumed" | "pending"));
    if normal || control_waits {
        let woke = wake_if_needed(port, cid, ids)?;
        out.insert("wake".into(), json!(woke));
    }
    Ok(out)
}

/// A Response of an intention that a wait group expected, arriving after that group is no longer active.
fn is_late_member(port: &dyn Port, cid: &str, message: &Value) -> Res<bool> {
    let intention_id = py::obj(message.get("correlation")).get("intention_id").cloned();
    let Some(intention_id) = intention_id.filter(|i| py::truthy(Some(i))) else { return Ok(false) };
    let journal = continuity_store::get(port, cid)?;
    let found = lock(&journal).expected_refs.contains(&py::str_of(&intention_id));
    Ok(found)
}

fn consume(port: &dyn Port, cid: &str, ids: &MatterIds, message_id: &str) -> Res<()> {
    update(port, &ids.mailbox, cid, "mailbox", |mut f| {
        let list = entries_mut(&mut f)?;
        if find_entry_index(list, message_id).is_none() {
            return Ok((None, ()));
        }
        list.retain(|x| x.get("message_id").and_then(Value::as_str) != Some(message_id));
        Ok((Some(f), ()))
    })
}

fn outcome(message: &Value) -> String {
    let content = message.get("content");
    if message["kind"] == "capacity_response" {
        if let Some(Value::Object(response)) = content.and_then(|c| c.get("response")) {
            if response.get("status").and_then(Value::as_str) == Some("error") {
                return "error".into();
            }
        }
    }
    match content.and_then(|c| c.get("outcome")).and_then(Value::as_str) {
        Some(o @ ("success" | "error")) => o.into(),
        _ => "success".into(),
    }
}

fn satisfied(group: &Value) -> bool {
    let (expected, received) = (py::list(group.get("expected")), py::list(group.get("received")));
    match group.get("condition").and_then(Value::as_str) {
        Some("all") => received.len() >= expected.len(),
        Some("any") => !received.is_empty(),
        Some("first_success") => {
            received.iter().any(|r| r.get("outcome").and_then(Value::as_str) == Some("success")) || received.len() >= expected.len()
        }
        Some("n_of_m") => received.len() as i64 >= group.get("n").and_then(py::int_of).unwrap_or(0),
        _ => false,
    }
}

/// #claim_entry + #capture + #evaluate_wait. Falls back to normal when the wait group is gone.
fn route_expected(port: &dyn Port, cid: &str, ids: &MatterIds, message: &Value, out: &mut Map<String, Value>) -> Res<()> {
    let mid = py::str_of(&message["id"]);
    let mailbox = port.matter_read(&ids.mailbox, None)?.content;
    if let Some(existing) = find_entry(&entries(&mailbox)?, &mid) {
        if existing.get("status").and_then(Value::as_str) == Some("claimed") {
            // routed already (the classification is fixed at first acceptance): a retry reports it, changes nothing
            out.insert("status".into(), json!("claimed"));
            out.insert("claimed_by".into(), existing.get("claimed_by").cloned().unwrap_or(Value::Null));
            return Ok(());
        }
    }
    let result = {
        let yielding = || port.yielding();
        let _lock = critical(&[cid], Some(&yielding));
        let mut capture = |mut f: Value| -> Res<(Option<Value>, Value)> {
            let group = matching_group(&f, message)?;
            for g in py::list(f.get("active_wait_groups")) {
                for r in py::list(g.get("received")) {
                    if r.get("message_id").and_then(Value::as_str) == Some(mid.as_str()) {
                        return Ok((None, json!({"outcome": "captured", "group_id": g["id"], "run_id": f.get("run_id"),
                            "satisfied": g.get("status").and_then(Value::as_str) == Some("satisfied")})));
                    }
                }
            }
            let Some(index) = group else { return Ok((None, json!({"outcome": "nomatch"}))) };
            let correlation = py::obj(message.get("correlation"));
            let run_id = f.get("run_id").cloned().unwrap_or(Value::Null);
            let status = py::str_of(f.get("status").ok_or_else(|| Fault::other("KeyError", "'status'"))?);
            let groups = f.get_mut("active_wait_groups").and_then(Value::as_array_mut).ok_or_else(|| Fault::other("KeyError", "'active_wait_groups'"))?;
            let group = &mut groups[index];
            let received: Vec<Value> = py::list(group.get("received")).iter().map(|r| r.get("expected_ref").cloned().unwrap_or(Value::Null)).collect();
            let item = py::list(group.get("expected"))
                .into_iter()
                .find(|i| {
                    !received.contains(i.get("ref").unwrap_or(&Value::Null))
                        && py::truthy(i.get("correlation"))
                        && py::obj(i.get("correlation")).iter().all(|(k, v)| correlation.get(k).unwrap_or(&Value::Null) == v)
                })
                .ok_or_else(|| Fault::other("StopIteration", ""))?;
            let entry = json!({"expected_ref": item["ref"], "message_id": mid, "outcome": outcome(message)});
            match group.get_mut("received").and_then(Value::as_array_mut) {
                Some(list) => list.push(entry),
                None => group["received"] = json!([entry]),
            }
            let now_satisfied = satisfied(group);
            if now_satisfied {
                group["status"] = json!("satisfied");
            }
            let group_id = group["id"].clone();
            let group_satisfied = group.get("status").and_then(Value::as_str) == Some("satisfied");
            if now_satisfied && status == "waiting" {
                f["status"] = json!("running");
            }
            Ok((Some(f), json!({"outcome": "captured", "group_id": group_id, "run_id": run_id, "satisfied": group_satisfied})))
        };
        let result = update_matter(port, &ids.runtime, None, Some("runtime"), None, &mut capture)?;
        if result["outcome"] == "nomatch" {
            update_matter(port, &ids.mailbox, None, Some("mailbox"), None, &mut |mut f: Value| {
                let list = entries_mut(&mut f)?;
                let Some(i) = find_entry_index(list, &mid) else { return Ok((None, ())) };
                let e = &mut list[i];
                if e.get("status").and_then(Value::as_str) != Some("pending") || e.get("priority").and_then(Value::as_str) == Some("normal") {
                    return Ok((None, ()));
                }
                e["priority"] = json!("normal");
                Ok((Some(f), ()))
            })?;
            out.insert("priority".into(), json!("normal"));
            return Ok(());
        }
        let run_id = result["run_id"].clone();
        update_matter(port, &ids.mailbox, None, Some("mailbox"), None, &mut |mut f: Value| {
            let list = entries_mut(&mut f)?;
            let Some(i) = find_entry_index(list, &mid) else { return Ok((None, ())) };
            let e = &mut list[i];
            if e.get("status").and_then(Value::as_str) == Some("claimed") && e.get("claimed_by") == Some(&run_id) {
                return Ok((None, ()));
            }
            e["status"] = json!("claimed");
            e["claimed_by"] = run_id.clone();
            Ok((Some(f), ()))
        })?;
        result
    };
    out.insert("status".into(), json!("claimed"));
    out.insert("claimed_by".into(), result["run_id"].clone());
    out.insert("wait_group_id".into(), result["group_id"].clone());
    if result["satisfied"] == Value::Bool(true) {
        liveness::notify(cid);
        let woke = wake_orphan(port, cid, result["run_id"].as_str())?;
        out.insert("wake".into(), json!(woke));
    }
    Ok(())
}

fn route_control(port: &dyn Port, cid: &str, ids: &MatterIds, message: &Value, out: &mut Map<String, Value>) -> Res<()> {
    let (action, content) = parse_control(message.get("content"))?;
    let rt = port.matter_read(&ids.runtime, None)?.content;
    let status = py::str_of(rt.get("status").ok_or_else(|| Fault::other("KeyError", "'status'"))?);
    let verdict = apply_when_not_running(port, cid, ids, &action, &content, &status)?;
    if verdict == DELETED {
        out.insert("status".into(), json!("deleted"));
        return Ok(());
    }
    if verdict == APPLIED {
        let mid = py::str_of(&message["id"]);
        update(port, &ids.mailbox, cid, "mailbox", |mut f| {
            let list = entries_mut(&mut f)?;
            let Some(i) = find_entry_index(list, &mid) else { return Ok((None, ())) };
            if list[i].get("status").and_then(Value::as_str) != Some("pending") {
                return Ok((None, ()));
            }
            list.retain(|x| x.get("message_id").and_then(Value::as_str) != Some(mid.as_str()));
            Ok((Some(f), ()))
        })?;
        out.insert("status".into(), json!("consumed"));
        return Ok(());
    }
    // deferred: stays pending; a live waiting run is told that a control is waiting for its safe point
    liveness::notify(cid);
    Ok(())
}

fn work_waits(state: &Value, mailbox: &Value) -> bool {
    py::list(mailbox.get("entries")).iter().any(|e| e.get("status").and_then(Value::as_str) == Some("pending"))
        || py::truthy(state.get("current_message_id"))
        || py::truthy(state.get("active_wait_groups"))
}

fn wake_if_needed(port: &dyn Port, cid: &str, ids: &MatterIds) -> Res<bool> {
    let rt = port.matter_read(&ids.runtime, None)?.content;
    match rt.get("status").and_then(Value::as_str) {
        Some("idle") => {
            let mbx = port.matter_read(&ids.mailbox, None)?.content;
            // pending work, or the interrupted chain of a suspended run that is now resumable
            if entries(&mbx)?.iter().any(|e| e.get("status").and_then(Value::as_str) == Some("pending"))
                || py::truthy(rt.get("current_message_id"))
                || py::truthy(rt.get("active_wait_groups"))
            {
                wake(port, cid)?;
                return Ok(true);
            }
            Ok(false)
        }
        Some("running" | "waiting") => {
            liveness::notify(cid);
            wake_orphan(port, cid, rt.get("run_id").and_then(Value::as_str))
        }
        _ => Ok(false), // suspended: no automatic wake
    }
}

/// Ask for the activation without waiting for the run, and make a terminal wake failure visible when work still needs that wake.
pub fn wake(port: &dyn Port, cid: &str) -> Res<()> {
    let own = port.own();
    let continuity = cid.to_string();
    let failed = move |error: Value| {
        // A timeout or a broken connection has an unknown outcome: re-read the durable state before saying that work was not woken.
        let report = || -> Res<()> {
            let ids = matter_ids(&continuity)?;
            let views = own.matter_read_many(&[ids.runtime.clone(), ids.mailbox.clone()])?;
            let state = &views[0].content;
            if !(state.get("status").and_then(Value::as_str) == Some("idle") && work_waits(state, &views[1].content)) {
                return Ok(());
            }
            let details = py::obj(error.get("details"));
            let reason = py::str_of(details.get("reason").unwrap_or(&json!("wake_failed")));
            let event = if reason == "busy" || reason == "loop busy" { "wake_refused" } else { "wake_failed" };
            let mut content = obj(json!({"event": event, "reason": reason}));
            if event == "wake_refused" {
                content.insert("attempts".into(), json!(wake_attempts()));
            }
            if py::truthy(details.get("outcome")) {
                content.insert("outcome".into(), details["outcome"].clone());
            }
            trace(own.as_ref(), &continuity, "error", Value::Object(content))?;
            Ok(())
        };
        let _ = report();
    };
    port.wake(&format!("{CONTEXT}/pilot.activate"), &json!({"continuity_id": cid, "wake": true}), Some(Box::new(failed)))
}

/// A running/waiting runtime whose run is not alive in this process is an orphan: recover it.
fn wake_orphan(port: &dyn Port, cid: &str, run_id: Option<&str>) -> Res<bool> {
    if liveness::is_alive(port, cid, run_id) {
        return Ok(false);
    }
    wake(port, cid)?;
    Ok(true)
}
