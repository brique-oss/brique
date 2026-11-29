/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The small JSON Schema subset a structured inference step uses (substrate/jsonschema.py): type, enum, properties, required,
//! additionalProperties, items, anyOf, description. Anything else in a schema is ignored by the validator, never trusted.

use std::collections::HashSet;

use brique_wrapper::Value;

use super::py;

pub const MAX_OPTIONAL_PARAMETERS: usize = 20;
pub const MAX_UNION_PARAMETERS: usize = 12;

fn type_ok(expected: &Value, value: &Value) -> bool {
    match expected.as_str().unwrap_or("") {
        "object" => value.is_object(),
        "array" => value.is_array(),
        "string" => value.is_string(),
        "boolean" => value.is_boolean(),
        "integer" => py::is_int(Some(value)),
        "number" => value.is_number(),
        "null" => value.is_null(),
        _ => false,
    }
}

/// `value in values` of Python: 1 == 1.0, True == 1.
pub fn py_in(value: &Value, values: &[Value]) -> bool {
    values.iter().any(|v| py_eq(v, value))
}

pub fn py_eq(a: &Value, b: &Value) -> bool {
    let number = |v: &Value| match v {
        Value::Bool(x) => Some(if *x { 1.0 } else { 0.0 }),
        Value::Number(n) => n.as_f64(),
        _ => None,
    };
    match (a, b) {
        (Value::Number(_) | Value::Bool(_), Value::Number(_) | Value::Bool(_)) => number(a) == number(b),
        (Value::Array(x), Value::Array(y)) => x.len() == y.len() && x.iter().zip(y).all(|(p, q)| py_eq(p, q)),
        (Value::Object(x), Value::Object(y)) => x.len() == y.len() && x.iter().all(|(k, v)| y.get(k).is_some_and(|w| py_eq(v, w))),
        _ => a == b,
    }
}

/// Every way `value` departs from `schema`; empty when it conforms.
pub fn violations(schema: &Value, value: &Value, path: &str) -> Vec<String> {
    let mut out = Vec::new();
    let Value::Object(schema) = schema else { return out };
    if let Some(any_of) = schema.get("anyOf") {
        let branches: Vec<Vec<String>> = py::list(Some(any_of)).iter().map(|b| violations(b, value, path)).collect();
        if !branches.iter().any(Vec::is_empty) {
            out.push(format!("{path}: matches none of the allowed forms"));
        }
        return out;
    }
    if let Some(declared) = schema.get("type").filter(|d| !d.is_null()) {
        let types = match declared {
            Value::Array(a) => a.clone(),
            other => vec![other.clone()],
        };
        if !types.iter().any(|t| type_ok(t, value)) {
            out.push(format!("{path}: expected {}, got {}", py::str_of(declared), py::type_name(value)));
            return out;
        }
    }
    if let Some(values) = schema.get("enum") {
        if !py_in(value, &py::list(Some(values))) {
            out.push(format!("{path}: {} is not one of {}", py::repr_of(value), py::str_of(values)));
        }
    }
    if let Value::Object(map) = value {
        let props = py::obj(schema.get("properties"));
        for key in py::list(schema.get("required")) {
            let key = py::str_of(&key);
            if !map.contains_key(&key) {
                out.push(format!("{path}.{key}: required value is missing"));
            }
        }
        if schema.get("additionalProperties") == Some(&Value::Bool(false)) {
            for key in map.keys() {
                if !props.contains_key(key) {
                    out.push(format!("{path}.{key}: unexpected property"));
                }
            }
        }
        for (key, sub) in &props {
            if let Some(item) = map.get(key) {
                out.extend(violations(sub, item, &format!("{path}.{key}")));
            }
        }
    }
    if let (Value::Array(items), Some(sub @ Value::Object(_))) = (value, schema.get("items")) {
        for (i, element) in items.iter().enumerate() {
            out.extend(violations(sub, element, &format!("{path}[{i}]")));
        }
    }
    out
}

/// Why a schema cannot be sent to a strict structured-output provider; empty when it can.
pub fn schema_problems(schema: &Value) -> Vec<String> {
    let mut problems = Vec::new();
    let (mut optional, mut unions) = (0usize, 0usize);
    fn walk(node: &Value, path: &str, problems: &mut Vec<String>, optional: &mut usize, unions: &mut usize) {
        let Value::Object(node) = node else { return };
        if node.contains_key("anyOf") || matches!(node.get("type"), Some(Value::Array(_))) {
            *unions += 1;
        }
        if node.get("type").and_then(Value::as_str) == Some("object") || node.contains_key("properties") {
            if !node.contains_key("properties") {
                problems.push(format!("{path}: an object needs explicit properties"));
            }
            if node.get("additionalProperties") != Some(&Value::Bool(false)) {
                problems.push(format!("{path}: an object must set additionalProperties to false"));
            }
            let props = py::obj(node.get("properties"));
            let required: HashSet<String> = py::list(node.get("required")).iter().map(py::str_of).collect();
            *optional += props.keys().filter(|k| !required.contains(*k)).count();
            for (key, sub) in &props {
                walk(sub, &format!("{path}.{key}"), problems, optional, unions);
            }
        }
        if let Some(items @ Value::Object(_)) = node.get("items") {
            walk(items, &format!("{path}[]"), problems, optional, unions);
        }
        for branch in py::list(node.get("anyOf")) {
            walk(&branch, path, problems, optional, unions);
        }
    }
    if schema.get("type").and_then(Value::as_str) != Some("object") {
        return vec!["$: the root of an output schema must be an object".into()];
    }
    walk(schema, "$", &mut problems, &mut optional, &mut unions);
    if optional > MAX_OPTIONAL_PARAMETERS {
        problems.push(format!("$: {optional} optional parameters (limit {MAX_OPTIONAL_PARAMETERS})"));
    }
    if unions > MAX_UNION_PARAMETERS {
        problems.push(format!("$: {unions} union-typed parameters (limit {MAX_UNION_PARAMETERS})"));
    }
    problems
}
