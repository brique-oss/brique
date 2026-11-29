/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The journal is the conversation (substrate/conversation.py): each line of a projection becomes a message with its role, in the order
//! of the journal. The text of a line is written compactly with ordered keys, so the same line is always the same bytes (what the
//! prompt cache of a provider reads).

use std::collections::{HashMap, HashSet};

use brique_wrapper::{json, Map, Value};

use super::frame::split_frame;
use super::mcp::{tool_result, TOOL_TURN};
use super::{evocation, py};

/// A text as it is; any other JSON value as compact JSON with its keys in order.
pub fn text_of(value: &Value) -> String {
    match value {
        Value::String(s) => s.clone(),
        other => py::canonical(other),
    }
}

fn said(role: &str, content: String) -> Value {
    json!({"role": role, "content": content})
}

/// The message a journal line says to the model, or None when the line is not part of the conversation.
pub fn message_of(line: &Value) -> Option<Value> {
    let kind = line.get("kind").and_then(Value::as_str)?;
    let content = line.get("content").cloned().unwrap_or(Value::Null);
    let inner = |key: &str| -> Value {
        match &content {
            Value::Object(o) => o.get(key).cloned().unwrap_or(Value::Null),
            other => other.clone(),
        }
    };
    Some(match kind {
        "user" => said("user", text_of(&content)),
        "continuity" => said("user", text_of(&json!({"from": line.get("from"), "content": content}))),
        "summary" => said("user", format!("Summary of the previous continuity:\n{}", text_of(&content))),
        "prompt" => said("user", text_of(&inner("instructions"))),
        "completion" => said("assistant", text_of(&inner("output"))),
        "pilot" => {
            let value = match &content {
                Value::Object(o) if o.contains_key("content") => o["content"].clone(),
                other => other.clone(),
            };
            said("assistant", text_of(&value))
        }
        "memory_evocation" => said("user", evocation::said(&if content.is_object() { content.clone() } else { json!({}) })),
        "capacity_intention" => said("assistant", text_of(&content)),
        "capacity_response" => {
            // the link between an answer and the intention it answers is said in the answer itself
            let intention_id = py::obj(line.get("correlation")).get("intention_id").cloned();
            let mut content = content.clone();
            if let (Some(id), Value::Object(o)) = (intention_id.filter(|i| py::truthy(Some(i))), &mut content) {
                o.insert("intention_id".into(), id);
            }
            said("user", text_of(&content))
        }
        _ => return None,
    })
}

fn is_tool_turn(line: &Value) -> bool {
    line.get("kind").and_then(Value::as_str) == Some("completion")
        && line.get("content").and_then(|c| c.get("step")).and_then(Value::as_str) == Some(TOOL_TURN)
}

fn intention_of(line: &Value) -> Value {
    py::obj(line.get("correlation")).get("intention_id").cloned().unwrap_or(Value::Null)
}

/// The messages of the lines; a native tool turn is followed at once by the results of all its calls.
fn with_tool_turns(lines: &[&Value]) -> Vec<Value> {
    if !lines.iter().any(|l| is_tool_turn(l)) {
        return lines.iter().filter_map(|l| message_of(l)).collect();
    }
    let mut answers: HashMap<String, usize> = HashMap::new();
    for (i, line) in lines.iter().enumerate() {
        if line.get("kind").and_then(Value::as_str) == Some("capacity_response") {
            answers.entry(py::repr_of(&intention_of(line))).or_insert(i);
        }
    }
    let mut used: HashSet<usize> = HashSet::new();
    let mut messages = Vec::new();
    for (i, line) in lines.iter().enumerate() {
        if is_tool_turn(line) {
            let content = &line["content"];
            messages.push(json!({"role": "assistant", "content": py::list(content.get("assistant_content"))}));
            let mut results = Vec::new();
            for call in py::list(content.get("calls")) {
                let key = py::repr_of(call.get("call_id").unwrap_or(&Value::Null));
                let (text, is_error) = match answers.get(&key) {
                    Some(&index) => {
                        used.insert(index);
                        let answer = lines[index];
                        let body = answer.get("content").filter(|c| c.is_object()).cloned().unwrap_or(json!({}));
                        tool_result(&body, call.get("name").and_then(Value::as_str))
                    }
                    None => ("The result of this call is not in this view of the history.".into(), true),
                };
                results.push(json!({"type": "tool_result", "call_id": call.get("id"), "content": text, "is_error": is_error}));
            }
            messages.push(json!({"role": "user", "content": results}));
        } else if !used.contains(&i) {
            if let Some(m) = message_of(line) {
                messages.push(m);
            }
        }
    }
    messages
}

/// (texts of the frame, messages of the conversation) of a projection view. Related continuities follow the own lines, each line
/// tagged with its continuity. The lines of the kinds in skip_kinds are not messages.
pub fn conversation(view: &Map<String, Value>, skip_kinds: &[&str]) -> (Vec<String>, Vec<Value>) {
    let (frame, shown) = split_frame(view);
    let own = py::list(shown.get("messages"));
    let kept: Vec<&Value> =
        own.iter().filter(|l| !l.get("kind").and_then(Value::as_str).is_some_and(|k| skip_kinds.contains(&k))).collect();
    let mut messages = with_tool_turns(&kept);
    let hidden: Vec<&str> = ["framework", "event", "projection", "error", "control"].iter().copied().chain(skip_kinds.iter().copied()).collect();
    for group in py::list(shown.get("related")) {
        for line in py::list(group.get("messages")) {
            if line.get("kind").and_then(Value::as_str).is_some_and(|k| hidden.contains(&k)) {
                continue;
            }
            if let Some(said) = message_of(&line) {
                messages.push(json!({"role": "user", "content": text_of(&json!({"continuity_id": group.get("continuity_id"),
                    "role": said["role"], "content": said["content"]}))}));
            }
        }
    }
    (frame, messages)
}
