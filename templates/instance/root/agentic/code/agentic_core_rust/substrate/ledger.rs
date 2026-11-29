/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The ledger of the calls a continuity made, written by the code from its journal when it succeeds (substrate/ledger.py). A free
//! excerpt of a result never enters it; only the identifiers a result carries do.

use std::collections::HashMap;

use brique_wrapper::{json, Map, Value};

use super::families::family_of;
use super::mcp::{outcome_of, CALL_CAPACITY};
use super::py;

pub const MARKER: &str =
    "\n\nLedger of the calls made so far (written by the runtime from the journal, exact; never repeat an effect listed here)";
pub const LIMIT: usize = 40;
const PARAMS_CHARS: usize = 160;
const ERROR_CHARS: usize = 120;
const MAX_IDS: usize = 6;

pub fn compact(value: &Value, limit: usize) -> String {
    let text = match value {
        Value::String(s) => s.clone(),
        other => py::canonical(other),
    };
    if py::len(&text) <= limit {
        text
    } else {
        format!("{}…", py::head(&text, limit - 1))
    }
}

/// The scalar fields named id or ending in _id that a result carries (a few levels deep).
pub fn identifiers(payload: Option<&Value>, depth: usize, found: &mut Vec<(String, String)>) {
    let Some(Value::Object(map)) = payload else { return };
    if depth > 3 {
        return;
    }
    for (key, item) in map {
        let scalar = matches!(item, Value::String(_)) || py::is_int(Some(item));
        if (key == "id" || key.ends_with("_id")) && scalar {
            found.push((key.clone(), py::str_of(item)));
        } else if item.is_object() {
            identifiers(Some(item), depth + 1, found);
        }
    }
}

pub fn line_of(intention: &Value, answer: Option<&Value>) -> String {
    let reference = py::str_of(intention.get("target_capacity").unwrap_or(&Value::Null));
    if reference == CALL_CAPACITY {
        let parameters = intention.get("parameters").filter(|p| p.is_object()).cloned().unwrap_or(json!({}));
        let show = |k: &str| py::str_of(parameters.get(k).unwrap_or(&Value::Null));
        let head = format!("- MCP tool {} (call {}) -> ", show("tool"), show("call_id"));
        return head + &answer.map(outcome_of).unwrap_or_else(|| "unanswered".into());
    }
    let head = format!("- {reference} {} -> ", compact(intention.get("parameters").unwrap_or(&Value::Null), PARAMS_CHARS));
    let Some(answer) = answer else {
        return head + if py::truthy(intention.get("await_response")) { "unanswered" } else { "sent, no answer awaited" };
    };
    if py::truthy(answer.get("unresolved")) || py::truthy(py::obj(answer.get("response")).get("unresolved")) {
        return head + "interrupted: state unknown (do not replay without a decision)";
    }
    let response = answer.get("response").filter(|r| r.is_object()).cloned().unwrap_or(json!({}));
    if response.get("status").and_then(Value::as_str) == Some("error")
        || response.get("error").is_some()
        || answer.get("outcome").and_then(Value::as_str) == Some("error")
    {
        let error = match (response.get("error"), answer.get("error")) {
            (Some(e), _) if py::truthy(Some(e)) => e.clone(),
            (_, Some(e)) if py::truthy(Some(e)) => e.clone(),
            _ => json!({}),
        };
        let error = if error.is_object() { error } else { json!({"message": error}) };
        let code = py::str_of(error.get("code").unwrap_or(&json!("")));
        let message = py::str_of(error.get("message").unwrap_or(&json!("")));
        return (head + &format!("error {code}: {}", compact(&json!(message), ERROR_CHARS))).replace("error : ", "error ");
    }
    let mut line = head + "ok";
    if family_of(&reference, &Map::new()).as_deref() != Some("reflexive") {
        let mut ids = Vec::new();
        identifiers(response.get("payload"), 0, &mut ids);
        ids.truncate(MAX_IDS);
        if !ids.is_empty() {
            line += &format!(" {}", ids.iter().map(|(k, v)| format!("{k}={v}")).collect::<Vec<_>>().join(" "));
        }
    }
    line
}

/// One line per call of the thread, in order; identical lines are grouped (x3).
pub fn calls_of(thread: &[Value]) -> Vec<String> {
    let mut answers: HashMap<String, Value> = HashMap::new();
    for message in thread {
        if message.get("kind").and_then(Value::as_str) == Some("capacity_response") {
            let intention_id = py::obj(message.get("correlation")).get("intention_id").cloned();
            if let (Some(id), Some(content @ Value::Object(_))) = (intention_id.filter(|i| py::truthy(Some(i))), message.get("content")) {
                answers.insert(py::repr_of(&id), content.clone());
            }
        }
    }
    let mut lines: Vec<String> = Vec::new();
    let mut counts: HashMap<String, usize> = HashMap::new();
    for message in thread {
        if message.get("kind").and_then(Value::as_str) != Some("capacity_intention") {
            continue;
        }
        let Some(intention @ Value::Object(_)) = message.get("content") else { continue };
        let key = py::repr_of(intention.get("id").unwrap_or(&Value::Null));
        let line = line_of(intention, answers.get(&key));
        let count = counts.entry(line.clone()).or_insert(0);
        if *count == 0 {
            lines.push(line);
        }
        *count += 1;
    }
    lines.into_iter().map(|l| if counts[&l] > 1 { format!("{l} (x{})", counts[&l]) } else { l }).collect()
}

/// The ledger carried by the summary this continuity started from, and the omitted count.
pub fn previous_ledger(thread: &[Value]) -> (Vec<String>, usize) {
    for message in thread {
        if message.get("kind").and_then(Value::as_str) != Some("summary") {
            continue;
        }
        let Some(Value::String(content)) = message.get("content") else { continue };
        let Some((_, block)) = content.split_once(MARKER) else { continue };
        let lines: Vec<String> = block.lines().filter(|r| r.starts_with("- ")).map(String::from).collect();
        let omitted = block
            .find('(')
            .and_then(|_| {
                block.match_indices('(').find_map(|(i, _)| {
                    let rest = &block[i + 1..];
                    let digits: String = rest.chars().take_while(char::is_ascii_digit).collect();
                    (!digits.is_empty() && rest[digits.len()..].starts_with(" earlier calls omitted)")).then(|| digits.parse().ok()).flatten()
                })
            })
            .unwrap_or(0);
        return (lines, omitted);
    }
    (Vec::new(), 0)
}

/// The text appended to a summary; empty when no call was ever made.
pub fn build_ledger(thread: &[Value]) -> String {
    let (carried, mut omitted) = previous_ledger(thread);
    let mut lines = carried;
    lines.extend(calls_of(thread));
    if lines.is_empty() {
        return String::new();
    }
    if lines.len() > LIMIT {
        omitted += lines.len() - LIMIT;
        lines = lines.split_off(lines.len() - LIMIT);
    }
    let mut out = format!("{MARKER}:");
    if omitted > 0 {
        out += &format!("\n({omitted} earlier calls omitted)");
    }
    out + "\n" + &lines.join("\n")
}

pub fn with_ledger(summary: &Value, ledger: &str) -> Value {
    if ledger.is_empty() {
        return summary.clone();
    }
    let text = match summary {
        Value::String(s) => s.clone(),
        other => py::dumps(other, py::Dumps { sort_keys: true, ensure_ascii: false, compact: false }),
    };
    Value::from(text + ledger)
}
