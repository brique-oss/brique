/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! pilot.launch: create a continuity for a pilot and hand it its first message (code/agentic_core_python/pilot_launch.py). A parent that
//! delegates a task (parent_id and message) waits for the pilot to finish it and gets its result as the answer; anything else answers at once.

use std::collections::{HashMap, HashSet};
use std::sync::OnceLock;

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{invalid, message_parked, wait_timeout, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, CONTEXT};
use crate::substrate::port::Port;
use crate::substrate::{continuity_store, event, liveness, py, settings};

pub const CAP: &str = "pilot.launch";
/// the sender of the first message of a root continuity: the person who opened it
const ROOT_SENDER: &str = "user:1";
/// a lineage followed through this many successions is not a lineage: stop following
const MAX_SUCCESSIONS: usize = 32;

fn setting(name: &str, default: f64, minimum: f64, what: &str, cell: &'static OnceLock<f64>) -> f64 {
    *cell.get_or_init(|| settings::float(name, default, minimum, what))
}

fn wait_timeout_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    setting("LAUNCH_WAIT_TIMEOUT_S", 3600.0, 1.0, "how long a launch waits for its pilot to finish the task; reaching it is a refusal", &V)
}

fn poll_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    setting("LAUNCH_POLL_S", 1.0, 0.05, "safety net while waiting: a run of this process that ends wakes the wait first", &V)
}

fn settle_s() -> f64 {
    static V: OnceLock<f64> = OnceLock::new();
    setting("LAUNCH_SETTLE_S", 0.3, 0.0, "how long the continuity must stay at rest before the task counts as finished", &V)
}

// <brique:import name="/root/agentic/continuity/continuity.create" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/mailbox/mailbox.send" signature="capacity" resolution="wrapper_internal">

// <brique:capacity name="pilot.launch">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #validate: nothing is done before everything asked is well formed ------------------------------------------
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let Some(pilot_ref @ Value::Object(_)) = params.get("pilot_ref") else { return Err(invalid("pilot_ref is required", Map::new())) };
    let intention = params.get("initial_intention").cloned().unwrap_or(Value::Null);
    if intention.is_null() || intention.as_str().is_some_and(|s| s.trim().is_empty()) {
        return Err(invalid("initial_intention is required", Map::new()));
    }
    let parent_id = if py::truthy(params.get("parent_id")) { Some(check_continuity_id(params.get("parent_id"))?) } else { None };
    let first = first_message(&cid, parent_id.as_deref(), params.get("message"))?;
    // --- #create: idempotent, and it checks that the pilot and the parent exist before anything is written -------------
    // <brique:section id="#create">
    let mut create = obj(json!({"continuity_id": cid, "pilot_ref": pilot_ref, "initial_intention": intention}));
    if let Some(parent) = &parent_id {
        create.insert("parent_id".into(), json!(parent));
    }
    let created = port.call(&format!("{CONTEXT}/continuity/continuity.create"), &Value::Object(create))?;
    // --- #hand_over: the message wakes the pilot; nothing is awaited here ---------
    // <brique:section id="#hand_over">
    let sent = match &first {
        Some(first) => Some(port.call(&format!("{CONTEXT}/mailbox/mailbox.send"), &json!({"continuity_id": cid, "message": first}))?),
        None => None,
    };
    let field = |k: &str| sent.as_ref().and_then(|s| s.get(k).cloned()).unwrap_or(Value::Null);
    let mut out = obj(json!({"continuity_id": cid, "created": py::truthy(created.get("created")), "message_id": field("message_id"), "seq": field("seq")}));
    // --- #await_result: the answer of an intention is the result of what it asked ---------------------------------------
    // <brique:section id="#await_result">
    if waits(params)? {
        let _keepalive = port.keepalive();
        let seq = if py::is_int(out.get("seq")) { out["seq"].as_i64().unwrap_or(0) } else { 0 };
        let message_id = first.as_ref().map(|f| f["id"].clone()).unwrap_or(Value::Null);
        out.extend(await_result(port, &cid, &message_id, seq)?);
    }
    Ok(out)
}
// </brique:capacity>

/// wait, as given, else true only for a parent delegating a task: an interface opening a chat must not wait.
fn waits(params: &Value) -> Res<bool> {
    let has_message = params.get("message").is_some_and(|m| !m.is_null());
    match params.get("wait") {
        None | Some(Value::Null) => Ok(py::truthy(params.get("parent_id")) && has_message),
        Some(Value::Bool(w)) => Ok(*w && has_message),
        Some(_) => Err(invalid("wait must be a boolean", Map::new())),
    }
}

/// Incremental view of the journal facts needed by pilot.launch.
#[derive(Default)]
struct JournalTail {
    cursor: i64,
    asked: HashSet<String>,
    answered: HashSet<String>,
    said: Vec<Value>,
    failures: HashMap<String, String>,
}

impl JournalTail {
    fn new(cursor: i64) -> Self {
        JournalTail { cursor, ..Default::default() }
    }

    fn refresh(&mut self, port: &dyn Port, cid: &str) -> Res<()> {
        for line in continuity_store::lines_after(port, cid, self.cursor)? {
            self.cursor = self.cursor.max(line.get("seq").and_then(py::int_of).unwrap_or(0));
            let content = line.get("content").cloned().unwrap_or(Value::Null);
            match line.get("kind").and_then(Value::as_str) {
                Some("capacity_intention") if content.is_object() && content.get("await_response") == Some(&Value::Bool(true)) => {
                    self.asked.insert(py::repr_of(content.get("id").unwrap_or(&Value::Null)));
                }
                Some("capacity_response") => {
                    self.answered.insert(py::repr_of(py::obj(line.get("correlation")).get("intention_id").unwrap_or(&Value::Null)));
                }
                Some("pilot") => {
                    let (value, kind) = match &content {
                        Value::Object(o) => (o.get("content").cloned().unwrap_or(content.clone()), o.get("kind").cloned().unwrap_or(Value::Null)),
                        other => (other.clone(), Value::Null),
                    };
                    self.said.push(json!({"to": line.get("to"), "kind": kind, "content": value}));
                }
                Some("error") if content.is_object() && content.get("event").and_then(Value::as_str) == Some("treatment_failed") => {
                    let error = py::or(content.get("error"), json!(""));
                    self.failures.insert(py::str_of(content.get("message_id").unwrap_or(&Value::Null)), py::head(&py::str_of(&error), 400));
                }
                _ => {}
            }
        }
        Ok(())
    }
}

/// Wait until the pilot is AT REST on the task, then read what it said.
fn await_result(port: &dyn Port, cid: &str, message_id: &Value, from_seq: i64) -> Res<Map<String, Value>> {
    let deadline = event::monotonic() + wait_timeout_s();
    let mut lineage = vec![cid.to_string()];
    let mut journals: HashMap<String, JournalTail> = HashMap::new();
    journals.insert(cid.to_string(), JournalTail::new((from_seq - 1).max(0)));
    loop {
        let head = lineage.last().cloned().unwrap_or_default();
        let header = port.matter_read(&matter_ids(&head)?.continuity, None)?.content;
        if let Some(successor) = header.get("successor_id").filter(|s| py::truthy(Some(s))).map(py::str_of) {
            if !lineage.contains(&successor) && lineage.len() < MAX_SUCCESSIONS {
                lineage.push(successor.clone()); // the continuity continued elsewhere: the successor goes on with the task
                journals.insert(successor, JournalTail::new(0));
                continue;
            }
        }
        let entries = crate::substrate::states::entries(&port.matter_read(&matter_ids(&head)?.mailbox, None)?.content)?;
        if let Some(failed) = entries.iter().find(|e| e.get("status").and_then(Value::as_str) == Some("failed")) {
            let failed_id = failed.get("message_id").cloned().unwrap_or(Value::Null);
            let journal = journals.get_mut(&head).expect("journal");
            let cause = match journal.refresh(port, &head) {
                Ok(()) => journal.failures.get(&py::str_of(&failed_id)).cloned().unwrap_or_default(),
                Err(f) if f.is("NotFound") => String::new(),
                Err(f) => return Err(f),
            };
            let mut details = obj(json!({"continuity_id": head, "message_id": failed_id, "attempts": failed.get("attempts")}));
            if !cause.is_empty() {
                details.insert("last_error".into(), json!(cause));
            }
            let message = if cause.is_empty() {
                "the pilot could not treat the message and set it aside".to_string()
            } else {
                format!("the pilot could not treat the message and set it aside: {cause}")
            };
            return Err(message_parked(message, details));
        }
        if at_rest(port, &head, journals.get_mut(&head).expect("journal"))? {
            event::sleep(settle_s()); // the Response of the last tool is written before its entry: look again before concluding
            if at_rest(port, &head, journals.get_mut(&head).expect("journal"))? {
                let result = result_of(port, &lineage, &mut journals)?;
                return Ok(obj(json!({"treated": true, "result": result})));
            }
        }
        let remaining = deadline - event::monotonic();
        if remaining <= 0.0 {
            return Err(wait_timeout("the pilot did not finish the task in time", crate::details! {"continuity_id": head, "message_id": message_id}));
        }
        let _slot = port.yielding(); // waiting for something that is not an answer of the engine must not hold a slot
        liveness::wait_change(&head, poll_s().min(remaining));
    }
}

/// Idle, nothing in the mailbox, no wait group, and no awaited intention of the task without its Response.
fn at_rest(port: &dyn Port, cid: &str, journal: &mut JournalTail) -> Res<bool> {
    let runtime = port.matter_read(&matter_ids(cid)?.runtime, None)?.content;
    if runtime.get("status").and_then(Value::as_str) != Some("idle") || py::truthy(runtime.get("active_wait_groups")) {
        return Ok(false);
    }
    if !crate::substrate::states::entries(&port.matter_read(&matter_ids(cid)?.mailbox, None)?.content)?.is_empty() {
        return Ok(false);
    }
    journal.refresh(port, cid)?;
    Ok(journal.asked.is_subset(&journal.answered))
}

/// What the pilot said while treating the message: the lines of kind pilot written after it, in the generations it went through.
fn result_of(port: &dyn Port, lineage: &[String], journals: &mut HashMap<String, JournalTail>) -> Res<Value> {
    let mut said: Vec<Value> = Vec::new();
    for cid in lineage {
        let journal = journals.get_mut(cid).expect("journal");
        match journal.refresh(port, cid) {
            Err(f) if f.is("NotFound") => continue,
            other => other?,
        }
        said.extend(journal.said.iter().cloned());
    }
    let text = said.iter().map(|m| py::str_of(&m["content"])).collect::<Vec<_>>().join("\n\n");
    Ok(json!({"text": text, "messages": said}))
}

/// The first message as mailbox.send takes it: a request (kind user) from the parent, or from the person for a root.
fn first_message(cid: &str, parent_id: Option<&str>, message: Option<&Value>) -> Res<Option<Value>> {
    let Some(message) = message.filter(|m| !m.is_null()) else { return Ok(None) };
    if !message.is_object() || message.get("content").map_or(true, Value::is_null) {
        return Err(invalid("message must carry content", Map::new()));
    }
    let given = message.get("id").cloned().unwrap_or(Value::Null);
    if !given.is_null() && !given.as_str().is_some_and(|g| !g.trim().is_empty()) {
        return Err(invalid("message.id must be a non-empty string", Map::new()));
    }
    let id = if py::truthy(Some(&given)) { given } else { json!(format!("{cid}_launch")) };
    let from = match parent_id {
        Some(p) => format!("continuity:{p}"),
        None => ROOT_SENDER.to_string(),
    };
    Ok(Some(json!({"id": id, "from": from, "kind": "user", "content": message["content"]})))
}
