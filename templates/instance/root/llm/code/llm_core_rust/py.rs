/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The few Python semantics the capacities rely on, so that they answer exactly as code/llm_core_python: what a value is worth
//! as a condition, how `str()` and `repr()` write it, and how integers add up.

use brique_wrapper::{CallError, Error, Map, Value};

/// The failure of a capacity that is not a typed error: the caller gets the generic `wrapper_capacity_failed`, the text stays in
/// the wrapper log (Python raises ValueError there).
pub fn failure(message: impl Into<String>) -> Error {
    message.into().into()
}

/// A typed error: it reaches the caller with this code, message and details.
pub fn typed(code: &str, message: impl Into<String>, details: Value) -> Error {
    Box::new(CallError::new(code, message, details.as_object().cloned().unwrap_or_default()))
}

/// `bool(value)` in Python: null, false, 0, "", [] and {} are false.
pub fn truthy(value: Option<&Value>) -> bool {
    match value {
        None | Some(Value::Null) => false,
        Some(Value::Bool(b)) => *b,
        Some(Value::Number(n)) => n.as_f64().is_some_and(|f| f != 0.0),
        Some(Value::String(s)) => !s.is_empty(),
        Some(Value::Array(a)) => !a.is_empty(),
        Some(Value::Object(o)) => !o.is_empty(),
    }
}

/// `value or default`.
pub fn or<'a>(value: Option<&'a Value>, default: &'a Value) -> &'a Value {
    if truthy(value) {
        value.unwrap_or(default)
    } else {
        default
    }
}

/// `x.get(key)` on a value that must be a dict; anything else fails as Python's AttributeError would.
pub fn dict(value: &Value) -> Result<&Map<String, Value>, Error> {
    value.as_object().ok_or_else(|| failure("a value that should be an object is not one"))
}

/// `(value or {})` that must then be a dict.
pub fn dict_or_empty(value: Option<&Value>) -> Result<Map<String, Value>, Error> {
    if truthy(value) {
        dict(value.unwrap_or(&Value::Null)).cloned()
    } else {
        Ok(Map::new())
    }
}

/// `str(value)` of Python.
pub fn str_of(value: &Value) -> String {
    match value {
        Value::Null => "None".into(),
        Value::Bool(true) => "True".into(),
        Value::Bool(false) => "False".into(),
        Value::String(s) => s.clone(),
        Value::Number(n) => match (n.as_i64(), n.as_u64(), n.as_f64()) {
            (Some(i), _, _) => i.to_string(),
            (_, Some(u), _) => u.to_string(),
            (_, _, Some(f)) if f.fract() == 0.0 && f.abs() < 1e16 => format!("{f:.1}"),
            (_, _, Some(f)) => f.to_string(),
            _ => n.to_string(),
        },
        other => repr_of(other),
    }
}

/// `repr()` of a Python string: single quotes unless the text holds one and no double quote.
pub fn repr_str(text: &str) -> String {
    let quote = if text.contains('\'') && !text.contains('"') { '"' } else { '\'' };
    let mut out = String::with_capacity(text.len() + 2);
    out.push(quote);
    for c in text.chars() {
        match c {
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            c if c == quote => {
                out.push('\\');
                out.push(c);
            }
            c if (c as u32) < 0x20 || c as u32 == 0x7f => out.push_str(&format!("\\x{:02x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push(quote);
    out
}

/// `repr()` of a Python value.
pub fn repr_of(value: &Value) -> String {
    match value {
        Value::String(s) => repr_str(s),
        Value::Array(items) => format!("[{}]", items.iter().map(repr_of).collect::<Vec<_>>().join(", ")),
        Value::Object(map) => {
            format!("{{{}}}", map.iter().map(|(k, v)| format!("{}: {}", repr_str(k), repr_of(v))).collect::<Vec<_>>().join(", "))
        }
        other => str_of(other),
    }
}

/// `repr(sorted(texts))` of a set of strings.
pub fn repr_sorted(texts: &[String]) -> String {
    let mut sorted = texts.to_vec();
    sorted.sort();
    format!("[{}]", sorted.iter().map(|t| repr_str(t)).collect::<Vec<_>>().join(", "))
}

/// `value or 0`.
pub fn or_zero(value: Option<&Value>) -> Value {
    if truthy(value) {
        value.cloned().unwrap_or(Value::from(0))
    } else {
        Value::from(0)
    }
}

/// `a + b + ...` of Python numbers: an integer while every term is one.
pub fn add(terms: &[Value]) -> Result<Value, Error> {
    if terms.iter().all(|t| t.as_i64().is_some()) {
        return Ok(Value::from(terms.iter().map(|t| t.as_i64().unwrap_or(0)).sum::<i64>()));
    }
    let mut sum = 0.0;
    for term in terms {
        sum += term.as_f64().ok_or_else(|| failure("a token count is not a number"))?;
    }
    Ok(serde_json::Number::from_f64(sum).map(Value::Number).unwrap_or(Value::Null))
}

/// `json.loads(text)`.
pub fn json_loads(text: &str) -> Result<Value, Error> {
    serde_json::from_str(text).map_err(|err| failure(format!("invalid JSON: {err}")))
}
