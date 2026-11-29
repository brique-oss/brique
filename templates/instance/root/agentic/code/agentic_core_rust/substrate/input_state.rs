/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The state of a request for input (substrate/input_state.py), read from the journal of the continuity that asks, and the wake-up
//! of whoever waits for its answer. A request is open until a response or a closure carries its request_id; the first in the journal wins.

use std::collections::HashMap;
use std::sync::{Arc, Mutex};

use brique_wrapper::{json, Value};

use super::event::Event;
use super::py;

pub const REQUEST: &str = "input_request";
pub const RESPONSE: &str = "input_response";
pub const CLOSED: &str = "input_closed";
pub const ANSWER_KINDS: &[&str] = &["text", "choice", "confirm"];
pub const CONFIRM: &[&str] = &["yes", "no"];

/// {status: absent | open | answered | closed, request, response, closed, seq} for one request.
pub fn state_of(lines: &[Value], request_id: &str) -> Value {
    let mut out = json!({"status": "absent", "request": null, "response": null, "closed": null, "seq": null});
    let mut sorted: Vec<&Value> = lines.iter().collect();
    sorted.sort_by_key(|m| m.get("seq").and_then(py::int_of).unwrap_or(0));
    for line in sorted {
        let Some(content @ Value::Object(_)) = line.get("content") else { continue };
        if line.get("kind").and_then(Value::as_str) != Some("event") || content.get("request_id").and_then(Value::as_str) != Some(request_id) {
            continue;
        }
        let open = out["status"] == "open";
        match content.get("event").and_then(Value::as_str) {
            Some(REQUEST) if out["request"].is_null() => {
                out["request"] = content.clone();
                out["seq"] = line.get("seq").cloned().unwrap_or(Value::Null);
                out["status"] = json!("open");
            }
            Some(RESPONSE) if open => {
                out["response"] = content.clone();
                out["status"] = json!("answered");
            }
            Some(CLOSED) if open => {
                out["closed"] = content.clone();
                out["status"] = json!("closed");
            }
            _ => {}
        }
    }
    out
}

/// The answer in the form the kind calls for, or a message saying what is wrong with it.
pub fn check_answer(kind: &str, choices: &[Value], answer: &Value) -> Result<Value, String> {
    match kind {
        "text" => match answer {
            Value::String(s) if !s.trim().is_empty() => Ok(answer.clone()),
            _ => Err("the answer must be a non-empty text".into()),
        },
        "choice" => match answer {
            Value::String(_) if choices.contains(answer) => Ok(answer.clone()),
            _ => Err(format!("the answer must be one of the choices: {}", choices.iter().map(py::str_of).collect::<Vec<_>>().join(", "))),
        },
        "confirm" => match answer.as_str() {
            Some(a) if CONFIRM.contains(&a) => Ok(answer.clone()),
            _ => Err("the answer must be yes or no".into()),
        },
        other => Err(format!("unknown answer kind {}", py::repr_str(other))),
    }
}

static EVENTS: Mutex<Option<HashMap<String, Arc<Event>>>> = Mutex::new(None);

fn with<T>(f: impl FnOnce(&mut HashMap<String, Arc<Event>>) -> T) -> T {
    f(EVENTS.lock().unwrap_or_else(|e| e.into_inner()).get_or_insert_with(HashMap::new))
}

/// Registered before reading the state: an answer that lands between the read and the wait is not missed. Dropped, it unregisters.
pub struct Watch {
    request_id: String,
    pub event: Arc<Event>,
}

impl Drop for Watch {
    fn drop(&mut self) {
        with(|events| events.remove(&self.request_id));
    }
}

pub fn watching(request_id: &str) -> Watch {
    let event = with(|events| events.entry(request_id.into()).or_insert_with(Event::new).clone());
    Watch { request_id: request_id.into(), event }
}

pub fn wake(request_id: &str) {
    if let Some(event) = with(|events| events.get(request_id).cloned()) {
        event.set();
    }
}

pub fn wait(event: &Event, timeout_s: f64) {
    event.wait(timeout_s);
    event.clear();
}

pub fn reset() {
    with(|events| events.clear());
}
