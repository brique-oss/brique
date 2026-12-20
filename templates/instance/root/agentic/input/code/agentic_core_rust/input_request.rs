/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! input.request: ask a person a precise question on behalf of a continuity, and answer with what they said
//! (code/agentic_core_python/input_request.py). Long-running: it waits for the answer.

use std::collections::HashSet;
use std::sync::OnceLock;

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{identity_conflict, invalid, request_cancelled, request_closed, wait_timeout, Fault, Res};
use crate::substrate::ids::{check_continuity_id, iso_millis, matter_ids, new_id, now, parse_iso, utc_millis};
use crate::substrate::journal::append_trace;
use crate::substrate::port::Port;
use crate::substrate::{continuity_store, input_state, py, settings};

pub const CAP: &str = "input.request";

fn input_timeout_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    *V.get_or_init(|| settings::float("INPUT_TIMEOUT_S", 86400.0, 1.0, "how long a request lives without an answer; the timeout_s of the call takes precedence"))
}

fn input_poll_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    *V.get_or_init(|| settings::float("INPUT_POLL_S", 1.0, 0.05, "safety net while waiting: an answer written in this process wakes the wait first"))
}

// <brique:capacity name="input.request">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #validate: nothing is written before everything asked is well formed --------------------------------------------
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let question = params.get("question").cloned().unwrap_or(Value::Null);
    if !question.as_str().is_some_and(|q| !q.trim().is_empty()) {
        return Err(invalid("question is required", Map::new()));
    }
    let kind = params.get("answer_kind").cloned().unwrap_or(json!("text"));
    if !kind.as_str().is_some_and(|k| input_state::ANSWER_KINDS.contains(&k)) {
        return Err(invalid("answer_kind must be text, choice or confirm", crate::details! {"answer_kind": kind}));
    }
    let kind_name = py::str_of(&kind);
    let choices = params.get("choices").cloned().unwrap_or(Value::Null);
    if kind_name == "choice" {
        let ok = match &choices {
            Value::Array(list) => {
                let distinct: HashSet<String> = list.iter().map(py::repr_of).collect();
                list.len() >= 2 && list.iter().all(|c| c.as_str().is_some_and(|s| !s.trim().is_empty())) && distinct.len() == list.len()
            }
            _ => false,
        };
        if !ok {
            return Err(invalid("a choice request needs at least two distinct texts in choices", Map::new()));
        }
    } else if !choices.is_null() {
        return Err(invalid("choices belong to a choice request only", Map::new()));
    }
    let timeout_s = params.get("timeout_s").cloned().unwrap_or(json!(input_timeout_s()));
    if !timeout_s.is_number() || timeout_s.as_f64().unwrap_or(0.0) <= 0.0 {
        return Err(invalid("timeout_s must be a positive number", Map::new()));
    }
    let given = params.get("request_id").cloned().unwrap_or(Value::Null);
    if !given.is_null() && !given.as_str().is_some_and(|g| !g.trim().is_empty()) {
        return Err(invalid("request_id must be a non-empty string", Map::new()));
    }
    let request_id = match &given {
        Value::String(g) if !g.is_empty() => g.clone(),
        _ => match port.intention_id() {
            Some(id) => format!("req_{id}"),
            None => new_id("req"),
        },
    };
    // --- #write: the request is a line of the journal, idempotent by its identifier -----------------------------------
    // <brique:section id="#write">
    check_continuity(port, &cid)?;
    let asked = utc_millis();
    let expires = (asked * 1000 + (timeout_s.as_f64().unwrap_or(0.0) * 1e6).round() as i64).div_euclid(1000);
    let mut content = obj(json!({"event": input_state::REQUEST, "request_id": request_id, "question": question, "answer_kind": kind,
        "asked_at": now(), "expires_at": iso_millis(expires)}));
    if kind_name == "choice" {
        content.insert("choices".into(), choices.clone());
    }
    let content = Value::Object(content);
    // an event line already in the journal is not given back by the append: the journal is the source
    let mut known = input_state::state_of(&continuity_store::all_messages(port, &cid)?, &request_id);
    let mut appended: Option<Value> = None;
    if known["request"].is_null() {
        let stored = append_trace(port, &cid, "event", content.clone(), None, None, Some(&format!("input_request_{request_id}")), None)?;
        let seq = stored.get("seq").and_then(py::int_of).unwrap_or(0);
        known = input_state::state_of(&continuity_store::lines_after(port, &cid, seq - 1)?, &request_id);
        appended = Some(stored);
    }
    let existing = if known["request"].is_null() { content.clone() } else { known["request"].clone() };
    let triple = |v: &Value| json!([v.get("question"), v.get("answer_kind"), v.get("choices")]);
    if triple(&existing) != json!([question, kind, content.get("choices")]) {
        return Err(identity_conflict("this request_id was used with another question", crate::details! {"request_id": request_id}));
    }
    let seq_value = if known["seq"].is_null() { appended.as_ref().map(|s| s["seq"].clone()).unwrap_or(Value::Null) } else { known["seq"].clone() };
    let stored = json!({"seq": seq_value, "kind": "event", "content": existing});
    let seq = py::int_of(&seq_value).ok_or_else(|| Fault::other("TypeError", "int() argument must be a string, a bytes-like object or a real number"))?;
    // --- #await: the answer of an intention is what the person said ----------------------------------------------------
    // <brique:section id="#await_answer">
    let _keepalive = port.keepalive();
    let watch = input_state::watching(&request_id);
    let mut cursor = seq;
    let mut state_lines = vec![stored];
    loop {
        let fresh = match continuity_store::lines_after(port, &cid, cursor) {
            Err(f) if f.is("NotFound") || f.is("RequestCancelled") => {
                close(port, &cid, &request_id, "cancelled", true)?;
                return Err(request_cancelled(
                    "the continuity that asked is gone",
                    crate::details! {"request_id": request_id, "continuity_id": cid},
                ));
            }
            other => other?,
        };
        for line in fresh {
            cursor = cursor.max(line.get("seq").and_then(py::int_of).unwrap_or(0));
            let c = line.get("content");
            if line.get("kind").and_then(Value::as_str) == Some("event")
                && c.is_some_and(Value::is_object)
                && c.and_then(|c| c.get("request_id")).and_then(Value::as_str) == Some(request_id.as_str())
            {
                state_lines.push(line);
            }
        }
        let state = input_state::state_of(&state_lines, &request_id);
        match state["status"].as_str() {
            Some("answered") => {
                let response = &state["response"];
                return Ok(obj(json!({"request_id": request_id, "answer": response.get("answer"), "answered_at": response.get("answered_at")})));
            }
            Some("closed") => return Err(closed_error(&state["closed"], &request_id)),
            _ => {}
        }
        let expiry = parse_iso(&py::str_of(existing.get("expires_at").unwrap_or(&Value::Null))).unwrap_or(0);
        let remaining = (expiry - utc_millis()) as f64 / 1000.0;
        if remaining <= 0.0 {
            close(port, &cid, &request_id, "timeout", false)?;
            return Err(wait_timeout("nobody answered in time", crate::details! {"request_id": request_id, "continuity_id": cid}));
        }
        match check_continuity(port, &cid) {
            Err(f) if f.is("NotFound") || f.is("RequestCancelled") => {
                close(port, &cid, &request_id, "cancelled", true)?;
                return Err(request_cancelled("the continuity that asked is gone", crate::details! {"request_id": request_id, "continuity_id": cid}));
            }
            other => other?,
        }
        let _slot = port.yielding(); // waiting for something that is not an answer of the engine must not hold a slot
        input_state::wait(&watch.event, input_poll_s().min(remaining));
    }
}
// </brique:capacity>

/// The continuity must exist and still be the one that answers: an archived one has been replaced by its successor.
fn check_continuity(port: &dyn Port, cid: &str) -> Res<()> {
    let header = port.matter_read(&matter_ids(cid)?.continuity, None)?.content;
    if header.get("status").and_then(Value::as_str) == Some("archived") {
        return Err(request_cancelled(
            "the continuity was replaced by its successor",
            crate::details! {"continuity_id": cid, "successor_id": header.get("successor_id")},
        ));
    }
    Ok(())
}

/// The closure is written once (idempotent by its identifier); a gone continuity has no journal left to write in.
fn close(port: &dyn Port, cid: &str, request_id: &str, reason: &str, quiet: bool) -> Res<()> {
    let written = append_trace(
        port,
        cid,
        "event",
        json!({"event": input_state::CLOSED, "request_id": request_id, "reason": reason, "closed_at": now()}),
        None,
        None,
        Some(&format!("input_closed_{request_id}")),
        None,
    );
    match written {
        Err(f) if f.is("NotFound") && quiet => Ok(()),
        other => other.map(|_| ()),
    }
}

fn closed_error(closed: &Value, request_id: &str) -> Fault {
    let details = crate::details! {"request_id": request_id};
    match closed.get("reason").and_then(Value::as_str) {
        Some("timeout") => wait_timeout("the request timed out", details),
        Some("cancelled") => request_cancelled("the request was cancelled", details),
        _ => request_closed("the request is closed", details),
    }
}
