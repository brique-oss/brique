/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! input.answer: answer an open request (code/agentic_core_python/input_answer.py). The first valid answer closes it; an invalid one
//! leaves it open.

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{already_answered, invalid, not_found, request_closed, Res};
use crate::substrate::ids::{check_continuity_id, now};
use crate::substrate::journal::append_trace;
use crate::substrate::port::Port;
use crate::substrate::{continuity_store, input_state, py};

pub const CAP: &str = "input.answer";

// <brique:capacity name="input.answer">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // <brique:section id="#validate">
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let request_id = params.get("request_id").cloned().unwrap_or(Value::Null);
    let Some(rid) = request_id.as_str().filter(|r| !r.trim().is_empty()).map(String::from) else {
        return Err(invalid("request_id is required", Map::new()));
    };
    let Some(answer) = params.get("answer").cloned() else { return Err(invalid("answer is required", Map::new())) };
    let state = input_state::state_of(&continuity_store::all_messages(port, &cid)?, &rid);
    match state["status"].as_str() {
        Some("absent") => {
            return Err(not_found("no such request in this continuity", crate::details! {"continuity_id": cid, "request_id": rid}));
        }
        Some("closed") => {
            return Err(request_closed(
                "the request is closed and cannot be answered",
                crate::details! {"request_id": rid, "reason_closed": state["closed"].get("reason")},
            ));
        }
        Some("answered") => return same_or_refuse(&state["response"], &answer, &rid),
        _ => {}
    }
    let request = &state["request"];
    let kind = py::str_of(request.get("answer_kind").unwrap_or(&Value::Null));
    let valid = input_state::check_answer(&kind, &py::list(request.get("choices")), &answer)
        .map_err(|message| invalid(message, crate::details! {"request_id": rid, "answer_kind": request.get("answer_kind")}))?;
    // <brique:section id="#record">
    append_trace(
        port,
        &cid,
        "event",
        json!({"event": input_state::RESPONSE, "request_id": rid, "answer": valid, "answered_at": now()}),
        None,
        None,
        Some(&format!("input_response_{rid}")),
        None,
    )?;
    input_state::wake(&rid); // the capacity that waits for it, in this process, goes on at once
    // a concurrent answer that came first is the one that counts: read what the journal holds
    let fin = input_state::state_of(&continuity_store::all_messages(port, &cid)?, &rid);
    let response = if py::truthy(Some(&fin["response"])) { fin["response"].clone() } else { json!({"answer": valid}) };
    same_or_refuse(&response, &valid, &rid)
}
// </brique:capacity>

fn same_or_refuse(response: &Value, answer: &Value, request_id: &str) -> Res<Map<String, Value>> {
    if !crate::substrate::jsonschema::py_eq(response.get("answer").unwrap_or(&Value::Null), answer) {
        return Err(already_answered("the request already has another answer", crate::details! {"request_id": request_id}));
    }
    Ok(obj(json!({"request_id": request_id, "answered": true})))
}
