/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The facts a continuity records about itself (substrate/journal.py), and the measure of an inference.

use brique_wrapper::{json, Map, Value};

use super::continuity_store;
use super::errors::Res;
use super::port::Port;
use super::py;

/// Record a fact of the continuity itself in its journal: one appended line, whose seq is its line number. The same id is recorded once.
pub fn append_trace(
    port: &dyn Port,
    continuity_id: &str,
    kind: &str,
    content: Value,
    to: Option<&str>,
    correlation: Option<Value>,
    message_id: Option<&str>,
    sender: Option<&str>,
) -> Res<Value> {
    let entry = json!({"kind": kind, "content": content, "to": to, "correlation": correlation, "id": message_id, "from": sender});
    let stored = continuity_store::append(port, continuity_id, &[entry])?;
    Ok(stored.into_iter().next().unwrap_or(Value::Null))
}

/// append_trace of a fact with nothing but its kind and content.
pub fn trace(port: &dyn Port, continuity_id: &str, kind: &str, content: Value) -> Res<Value> {
    append_trace(port, continuity_id, kind, content, None, None, None, None)
}

/// The breakdown of what a provider reported for one inference, each field only if known.
pub fn usage_detail(usage: &Value, response: Option<&Value>, window: Option<i64>) -> Map<String, Value> {
    let mut detail = Map::new();
    let total = usage.get("input_tokens");
    let (read, created) = (usage.get("cached_input_tokens"), usage.get("cache_creation_input_tokens"));
    let int = |v: Option<&Value>| if py::is_int(v) { v.and_then(Value::as_i64) } else { None };
    if let Some(r) = int(read) {
        detail.insert("cache_read_tokens".into(), json!(r));
    }
    if let Some(c) = int(created) {
        detail.insert("cache_creation_tokens".into(), json!(c));
    }
    if let (Some(t), true) = (int(total), int(read).is_some() || int(created).is_some()) {
        detail.insert("uncached_input_tokens".into(), json!((t - int(read).unwrap_or(0) - int(created).unwrap_or(0)).max(0)));
    }
    if let Some(o) = int(usage.get("output_tokens")) {
        detail.insert("output_tokens".into(), json!(o));
    }
    let response = response.cloned().filter(|r| py::truthy(Some(r))).unwrap_or(json!({}));
    let resolved = py::obj(response.get("resolved"));
    if py::truthy(resolved.get("model")) {
        let model = if py::truthy(resolved.get("provider")) {
            format!("{}/{}", py::str_of(&resolved["provider"]), py::str_of(&resolved["model"]))
        } else {
            py::str_of(&resolved["model"])
        };
        detail.insert("model".into(), json!(model));
    }
    if py::is_number(response.get("duration_ms")) {
        detail.insert("duration_ms".into(), response["duration_ms"].clone());
    }
    if let Some(w) = window.filter(|w| *w > 0) {
        detail.insert("window_tokens".into(), json!(w));
    }
    detail
}

/// The follow-up fact that says how many tokens the context of an inference held (kind event, inference_measured).
pub fn measure_line(message_id: Option<&str>, tokens: i64, estimated: bool, detail: Option<&Map<String, Value>>) -> Value {
    let mut content = Map::new();
    content.insert("event".into(), json!("inference_measured"));
    content.insert("input_tokens".into(), json!(tokens));
    if let Some(mid) = message_id.filter(|m| !m.is_empty()) {
        content.insert("message_id".into(), json!(mid));
    }
    if estimated {
        content.insert("estimated".into(), json!(true));
    } else if let Some(detail) = detail {
        for (k, v) in detail {
            content.insert(k.clone(), v.clone());
        }
    }
    json!({"kind": "event", "content": content})
}
