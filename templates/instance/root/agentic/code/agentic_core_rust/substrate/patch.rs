/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Semantic operations applied to the content of a Matter (substrate/patch.py): derived from what was just read, applied locally
//! and committed with one guarded write. add and remove are idempotent on a list value.

use brique_wrapper::Value;

use super::errors::{Fault, Res};

fn step<'a>(node: &'a mut Value, segment: &Value) -> Res<&'a mut Value> {
    match (node, segment) {
        (Value::Object(o), Value::String(k)) => o.get_mut(k).ok_or_else(|| Fault::other("KeyError", super::py::repr_str(k))),
        (Value::Array(a), Value::Number(n)) => {
            let i = n.as_i64().unwrap_or(0);
            let len = a.len() as i64;
            let i = if i < 0 { i + len } else { i };
            a.get_mut(i as usize).ok_or_else(|| Fault::other("IndexError", "list index out of range"))
        }
        _ => Err(Fault::other("TypeError", "the path does not lead to a value")),
    }
}

pub fn apply_operations(document: &Value, operations: &[Value]) -> Res<Value> {
    let mut doc = document.clone();
    for op in operations {
        let path = op.get("path").and_then(Value::as_array).cloned().unwrap_or_default();
        let Some((last, parents)) = path.split_last() else { return Err(Fault::other("IndexError", "list index out of range")) };
        let mut parent = &mut doc;
        for segment in parents {
            parent = step(parent, segment)?;
        }
        let key = last.as_str().unwrap_or_default().to_string();
        let kind = op.get("op").and_then(Value::as_str).unwrap_or_default();
        let value = op.get("value").cloned().unwrap_or(Value::Null);
        let Value::Object(map) = parent else { return Err(Fault::other("TypeError", "the parent of a semantic operation is not an object")) };
        match kind {
            "add" => {
                let target = map.entry(key).or_insert_with(|| Value::Array(Vec::new()));
                if let Value::Array(items) = target {
                    if !items.contains(&value) {
                        items.push(value);
                    }
                }
            }
            "remove" => {
                if let Some(Value::Array(items)) = map.get_mut(&key) {
                    if let Some(pos) = items.iter().position(|v| v == &value) {
                        items.remove(pos);
                    }
                }
            }
            "delete" => {
                map.shift_remove(&key);
            }
            "set" => {
                map.insert(key, value);
            }
            other => return Err(Fault::bug(format!("unsupported semantic operation {}", super::py::repr_str(other)))),
        }
    }
    Ok(doc)
}
