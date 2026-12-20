/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The explicit initial disposition of a Matter pilot (prompt/code/agentic_core_python/prompt_compose.py, /root/agentic/prompt/document/prompt_composition).
//!
//! A pilot_definition with prompt_matters composes its disposition from those text Matters, in their order, joined by a blank line,
//! then its prompt when that is a non-empty string. Resolved once per effective activation (and again after set_pilot), never written
//! back. A malformed list or an unreadable Matter is a ConfigurationError that names the index, the context and the matter_id.

use brique_wrapper::{json, Map, Value};

use crate::substrate::errors::{Fault, Res};
use crate::substrate::port::Port;
use crate::substrate::py;

/// The separator of the prompt parts of pilot.infer.
pub const SEPARATOR: &str = "\n\n";
pub const FIELD: &str = "prompt_matters";

/// `posixpath.normpath(value) == value` for a path under /root, without `*` or `\`.
fn canonical_context(value: &Value) -> bool {
    let Some(text) = value.as_str() else { return false };
    if text.contains('*') || text.contains('\\') {
        return false;
    }
    if text == "/root" {
        return true;
    }
    let Some(rest) = text.strip_prefix("/root/") else { return false };
    rest.split('/').all(|segment| !segment.is_empty() && segment != "." && segment != "..")
}

fn valid_id(value: &Value) -> bool {
    let Some(text) = value.as_str() else { return false };
    !text.is_empty() && text == text.trim() && !text.contains('/') && !text.contains('\\') && !text.contains("..")
}

fn fail(message: String, index: Option<usize>, reference: Option<&Value>, reason: &str, extra: Option<(&str, Value)>) -> Fault {
    let mut details = Map::new();
    details.insert("problem".into(), Value::from(reason));
    if let Some(index) = index {
        details.insert("index".into(), Value::from(index));
    }
    if let Some(Value::Object(r)) = reference {
        details.insert("context".into(), r.get("context").cloned().unwrap_or(Value::Null));
        details.insert("matter_id".into(), r.get("id").cloned().unwrap_or(Value::Null));
    }
    if let Some((key, value)) = extra {
        details.insert(key.into(), value);
    }
    Fault::new("ConfigurationError", message, details)
}

/// The coordinates of a reference as given, even a malformed one.
fn place(index: usize, reference: &Value) -> String {
    match reference {
        Value::Object(r) if r.contains_key("context") || r.contains_key("id") => format!(
            "prompt_matters[{index}] (context {}, id {})",
            py::repr_of(r.get("context").unwrap_or(&Value::Null)),
            py::repr_of(r.get("id").unwrap_or(&Value::Null))
        ),
        _ => format!("prompt_matters[{index}]"),
    }
}

/// The prompt_matters of a pilot_definition, checked, or None when the field is absent (the legacy disposition).
pub fn references(pilot: &Value) -> Res<Option<Vec<(String, String)>>> {
    let Some(value) = pilot.get(FIELD) else { return Ok(None) };
    let items = match value {
        Value::Array(items) if !items.is_empty() => items,
        _ => return Err(fail("prompt_matters must be a non-empty list of { context, id }".into(), None, None, "invalid_prompt_matters", None)),
    };
    if pilot.get("prompt").is_some_and(|p| !p.is_null() && !p.is_string()) {
        return Err(fail("with prompt_matters, prompt is optional and, when given, a string".into(), None, None, "invalid_prompt_matters", None));
    }
    let mut out: Vec<(String, String)> = Vec::new();
    for (index, reference) in items.iter().enumerate() {
        let exact = reference.as_object().is_some_and(|r| r.len() == 2 && r.contains_key("context") && r.contains_key("id"));
        if !exact {
            return Err(fail(format!("{} must be exactly {{ context, id }}", place(index, reference)), Some(index), Some(reference),
                "invalid_prompt_matters", None));
        }
        if !canonical_context(&reference["context"]) || !valid_id(&reference["id"]) {
            return Err(fail(format!("{} needs a canonical absolute context and a matter id", place(index, reference)), Some(index),
                Some(reference), "invalid_prompt_matters", None));
        }
        let key = (py::str_of(&reference["context"]), py::str_of(&reference["id"]));
        if out.contains(&key) {
            return Err(fail(format!("prompt_matters[{index}] ({}/{}) is listed twice", key.0, key.1), Some(index), Some(reference),
                "invalid_prompt_matters", None));
        }
        out.push(key);
    }
    Ok(Some(out))
}

/// The composed disposition of a pilot_definition, or None for the legacy one. Each substance is read verbatim through the port.
pub fn compose(port: &dyn Port, pilot: &Value) -> Res<Option<String>> {
    let Some(refs) = references(pilot)? else { return Ok(None) };
    let mut parts: Vec<String> = Vec::with_capacity(refs.len() + 1);
    for (index, (context, id)) in refs.iter().enumerate() {
        let reference = serde_json_ref(context, id);
        let text = match port.matter_read_text(context, id) {
            Ok(text) => text,
            Err(f) if f.is_agentic() => {
                return Err(fail(format!("prompt_matters[{index}] ({context}/{id}) cannot be read: {}", f.message), Some(index), Some(&reference),
                    "prompt_matter_unreadable", Some(("cause", Value::from(f.reason.clone())))));
            }
            Err(f) => return Err(f),
        };
        if text.trim().is_empty() {
            return Err(fail(format!("prompt_matters[{index}] ({context}/{id}) is empty"), Some(index), Some(&reference), "prompt_matter_empty", None));
        }
        parts.push(text);
    }
    if let Some(Value::String(prompt)) = pilot.get("prompt") {
        if !prompt.is_empty() {
            // a non-empty string, as it is (prompt_composition section 2)
            parts.push(prompt.clone());
        }
    }
    Ok(Some(parts.join(SEPARATOR)))
}

fn serde_json_ref(context: &str, id: &str) -> Value {
    let mut r = Map::new();
    r.insert("context".into(), Value::from(context));
    r.insert("id".into(), Value::from(id));
    Value::Object(r)
}

#[cfg(test)]
mod tests {
    use super::*;
    use brique_wrapper::json;

    fn problem(pilot: Value) -> String {
        let f = references(&pilot).unwrap_err();
        assert_eq!((f.code.as_deref(), f.reason.as_str()), (Some("configuration"), "pilot_configuration"));
        f.message
    }

    #[test]
    fn absent_is_the_legacy_disposition() {
        assert_eq!(references(&json!({"prompt": "p"})).unwrap(), None);
    }

    #[test]
    fn malformed_lists_are_refused_with_their_coordinates() {
        assert!(problem(json!({"prompt_matters": []})).contains("non-empty list"));
        assert!(problem(json!({"prompt_matters": null})).contains("non-empty list"));
        assert!(problem(json!({"prompt_matters": [{"context": "/root/a", "id": "x"}], "prompt": 3})).contains("prompt is optional"));
        assert_eq!(problem(json!({"prompt_matters": [{"context": "/root/a/../b", "id": "x"}]})),
            "prompt_matters[0] (context '/root/a/../b', id 'x') needs a canonical absolute context and a matter id");
        assert!(problem(json!({"prompt_matters": [{"context": "/root/*", "id": "x"}]})).contains("canonical"));
        assert!(problem(json!({"prompt_matters": [{"context": "/root/a/", "id": "x"}]})).contains("canonical"));
        assert!(problem(json!({"prompt_matters": [{"context": "/rootx", "id": "x"}]})).contains("canonical"));
        assert!(problem(json!({"prompt_matters": [{"context": "/root/a", "id": " x"}]})).contains("canonical"));
        assert_eq!(problem(json!({"prompt_matters": [{"context": "/root/a"}]})), "prompt_matters[0] (context '/root/a', id None) must be exactly { context, id }");
        assert_eq!(problem(json!({"prompt_matters": ["x"]})), "prompt_matters[0] must be exactly { context, id }");
        assert_eq!(problem(json!({"prompt_matters": [{"context": "/root/a", "id": "x"}, {"context": "/root/a", "id": "x"}]})),
            "prompt_matters[1] (/root/a/x) is listed twice");
        assert_eq!(references(&json!({"prompt_matters": [{"context": "/root", "id": "x"}]})).unwrap().unwrap(), vec![("/root".into(), "x".into())]);
    }
}


pub const CAP: &str = "prompt.compose";

// <brique:capacity name="prompt.compose">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let mut payload = Map::new();
    payload.insert("disposition".into(), json!(compose(port, params)?));
    Ok(payload)
}
// </brique:capacity>
