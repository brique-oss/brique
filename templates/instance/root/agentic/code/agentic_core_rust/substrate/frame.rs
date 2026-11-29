/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The cognitive frame of a continuity (substrate/frame.py): the pinned lines (kind framework) of a projection, set at the head of the
//! system text.

use brique_wrapper::{Map, Value};

use super::kinds::{has, PINNED_KINDS};

fn kind(m: &Value) -> Option<&str> {
    m.get("kind").and_then(Value::as_str)
}

/// (texts of the pinned lines, the view without them). A view without such lines comes back as it is.
pub fn split_frame(view: &Map<String, Value>) -> (Vec<String>, Map<String, Value>) {
    let messages = super::py::list(view.get("messages"));
    let pinned: Vec<&Value> = messages.iter().filter(|m| has(PINNED_KINDS, kind(m))).collect();
    if pinned.is_empty() {
        return (Vec::new(), view.clone());
    }
    let mut texts = Vec::new();
    for m in pinned {
        let content = m.get("content");
        let text = match content {
            Some(Value::Object(o)) => o.get("text"),
            other => other,
        };
        if let Some(Value::String(t)) = text {
            if !t.trim().is_empty() {
                texts.push(t.clone());
            }
        }
    }
    let mut out = view.clone();
    out.insert("messages".into(), Value::Array(messages.iter().filter(|m| !has(PINNED_KINDS, kind(m))).cloned().collect()));
    (texts, out)
}
