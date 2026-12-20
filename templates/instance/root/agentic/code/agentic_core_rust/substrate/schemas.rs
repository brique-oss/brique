/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The data schemas of agentic_core (substrate/schemas.py). The engine never enforces schemas, so agentic_core validates every state
//! it writes and every structured value it accepts. A gabarit is the contract: keys carry [] (open), a list of admissible values, a
//! nested object, or {schema_ref, cardinality}. A key is required when its note starts with "Required." or "Required and".

use std::collections::HashMap;
use std::sync::OnceLock;

use brique_wrapper::{json, Map, Value};

use super::errors::{invalid, Fault, Res};
use super::py;

include!(concat!(env!("OUT_DIR"), "/schemas_table.rs"));

fn table() -> &'static HashMap<&'static str, Value> {
    static TABLE: OnceLock<HashMap<&'static str, Value>> = OnceLock::new();
    TABLE.get_or_init(|| {
        SCHEMAS.iter().map(|(name, text)| (*name, serde_json::from_str(text).unwrap_or_else(|e| panic!("schema {name}: {e}")))).collect()
    })
}

/// Resolve a Schema within its owning Context or by its absolute Brique address.
/// Bare internal names must identify a unique Schema in the Agentic catalogue.
fn resolve_schema(name: &str, owner: Option<&str>) -> Res<String> {
    let reference = if name.starts_with('/') {
        name.to_owned()
    } else if let Some(owner) = owner {
        let (context, _) = owner.rsplit_once("/schema/").expect("owning Schema address");
        format!("{context}/schema/{name}")
    } else {
        let mut matches = table().keys().filter(|reference| reference.rsplit('/').next() == Some(name));
        let unknown = || Fault::other("FileNotFoundError", format!("Unknown or ambiguous Agentic Schema: {name}"));
        let reference = matches.next().ok_or_else(unknown)?;
        if matches.next().is_some() {
            return Err(unknown());
        }
        (*reference).to_string()
    };
    if !table().contains_key(reference.as_str()) {
        return Err(Fault::other("FileNotFoundError", format!("Schema not found: {reference}")));
    }
    Ok(reference)
}

pub fn schema_reference(name: &str) -> Res<String> {
    resolve_schema(name, None)
}

pub fn load_schema(name: &str) -> Res<&'static Value> {
    let reference = schema_reference(name)?;
    Ok(&table()[reference.as_str()])
}

/// The gabarit of a data schema: its functional section.
pub fn gabarit(schema: &Value) -> Map<String, Value> {
    py::obj(schema.get("functional"))
}

fn schema_gabarit(name: &str, owner: Option<&str>) -> Res<(String, Map<String, Value>)> {
    let reference = resolve_schema(name, owner)?;
    let shape = gabarit(&table()[reference.as_str()]);
    Ok((reference, shape))
}

/// The keys of a gabarit that are not notes.
pub fn keys(name: &str) -> Res<Vec<String>> {
    Ok(schema_gabarit(name, None)?.1.keys().filter(|k| !k.starts_with('_')).cloned().collect())
}

fn is_required(note: Option<&Value>) -> bool {
    let text = match note {
        Some(Value::String(s)) => s.trim_start().to_string(),
        Some(v) if py::truthy(Some(v)) => py::str_of(v),
        _ => String::new(),
    };
    text.starts_with("Required.") || text.starts_with("Required and")
}

fn note<'a>(gabarit: &'a Map<String, Value>, key: &str) -> Option<&'a Value> {
    gabarit.get(&format!("_{key}_note"))
}

fn check(gabarit: &Map<String, Value>, value: &Value, path: &str, errors: &mut Vec<String>, owner: &str) -> Res<()> {
    let Value::Object(value) = value else {
        errors.push(format!("{}: expected an object", if path.is_empty() { "<root>" } else { path }));
        return Ok(());
    };
    let keys: Vec<&String> = gabarit.keys().filter(|k| !k.starts_with('_')).collect();
    for key in value.keys() {
        if !keys.contains(&key) {
            errors.push(format!("{path}{key}: unexpected key"));
        }
    }
    for key in keys {
        let spec = &gabarit[key.as_str()];
        let present = value.get(key).is_some_and(|v| !v.is_null());
        if !present {
            if is_required(note(gabarit, key)) {
                if !value.contains_key(key) {
                    errors.push(format!("{path}{key}: required key is missing"));
                } else {
                    errors.push(format!("{path}{key}: required value is null"));
                }
            }
            continue;
        }
        let item = &value[key.as_str()];
        match spec {
            Value::Array(admissible) => {
                if !admissible.is_empty() && !super::jsonschema::py_in(item, admissible) {
                    errors.push(format!("{path}{key}: {} is not one of {}", py::repr_of(item), py::repr_of(spec)));
                }
            }
            Value::Object(o) if o.get("schema_ref").and_then(Value::as_str).is_some() => {
                let (reference, sub) = schema_gabarit(&py::str_of(&o["schema_ref"]), Some(owner))?;
                if o.get("cardinality").and_then(Value::as_str) == Some("many") {
                    let Value::Array(elements) = item else {
                        errors.push(format!("{path}{key}: expected a list"));
                        continue;
                    };
                    for (i, element) in elements.iter().enumerate() {
                        check(&sub, element, &format!("{path}{key}[{i}]."), errors, &reference)?;
                    }
                } else {
                    check(&sub, item, &format!("{path}{key}."), errors, &reference)?;
                }
            }
            Value::Object(o) => check(o, item, &format!("{path}{key}."), errors, owner)?,
            _ => {}
        }
    }
    Ok(())
}

pub fn validate_value(schema_name: &str, value: &Value) -> Res<()> {
    let mut errors = Vec::new();
    let (reference, shape) = schema_gabarit(schema_name, None)?;
    check(&shape, value, "", &mut errors, &reference)?;
    if !errors.is_empty() {
        let shown: Vec<&str> = errors.iter().take(8).map(String::as_str).collect();
        return Err(invalid(
            format!("{schema_name} violates its schema: {}", shown.join("; ")),
            crate::details! {"schema": schema_name, "errors": errors},
        ));
    }
    Ok(())
}

/// Validate the content of a Matter of the given kind against its data schema.
pub fn validate_state(kind: &str, content: &Value) -> Res<()> {
    let name = if kind.ends_with("_data") { kind.to_string() } else { format!("{kind}_data") };
    validate_value(&name, content)
}

// --- provider-facing projection of a gabarit ----------------------------------------------------------
const LEAF_INTEGER: &[&str] = &["n", "limit", "min_seq", "max_seq", "budget"];
const LEAF_BOOLEAN: &[&str] = &["await_response", "include_parent", "include_children"];
const LEAF_STRING_ARRAY: &[&str] = &["include_kinds", "exclude_kinds", "message_ids", "continuity_ids"];
pub const LEAF_FREE_JSON: &[&str] = &["parameters", "content", "intention_update", "projection", "correlation"];
fn free_json_hint(key: &str) -> Option<&'static str> {
    match key {
        "projection" => Some(
            "JSON object as text. Keys: include_kinds, exclude_kinds, from, to, min_seq, max_seq, message_ids, limit, \
             selection (first|last|all), budget, include_parent, include_children, continuity_ids.",
        ),
        "correlation" => Some("JSON object as text. Keys: causation_id, intention_id, wait_group_id, continuity_id."),
        _ => None,
    }
}
const SYSTEM_MANAGED: &str = "Assigned by agentic_core";

/// First informative sentence of a note ("Optional." / "Required." carry nothing for a model).
fn first_sentence(note: Option<&Value>) -> String {
    let text = match note {
        Some(v) if py::truthy(Some(v)) => py::str_of(v),
        _ => String::new(),
    };
    for sentence in text.split(". ") {
        let sentence = sentence.trim().trim_end_matches('.');
        if !sentence.is_empty() && sentence != "Optional" && sentence != "Required" {
            return format!("{sentence}.");
        }
    }
    String::new()
}

/// Strict-compatible JSON Schema of a gabarit: closed, fully typed objects. style "nullable" (every property required and nullable)
/// or "optional" (only the properties always present are required, nothing is a union).
pub fn provider_schema(schema_name: &str, describe_depth: i64, style: &str) -> Res<Value> {
    if style != "nullable" && style != "optional" {
        return Err(Fault::bug("style must be nullable or optional"));
    }
    let optional = style == "optional";
    let wrap = |node: Value, description: Option<&str>| -> Value {
        if optional {
            return match description {
                Some(d) => {
                    let mut m = node.as_object().cloned().unwrap_or_default();
                    m.insert("description".into(), Value::from(d));
                    Value::Object(m)
                }
                None => node,
            };
        }
        let mut out = Map::new();
        if let Some(d) = description {
            out.insert("description".into(), Value::from(d));
        }
        out.insert("anyOf".into(), json!([node, {"type": "null"}]));
        Value::Object(out)
    };
    let leaf = |key: &str, spec: &[Value]| -> Value {
        if !spec.is_empty() {
            return wrap(json!({"type": "string", "enum": spec}), None);
        }
        if LEAF_INTEGER.contains(&key) {
            return wrap(json!({"type": "integer"}), None);
        }
        if LEAF_BOOLEAN.contains(&key) {
            return wrap(json!({"type": "boolean"}), None);
        }
        if LEAF_STRING_ARRAY.contains(&key) {
            return wrap(json!({"type": "array", "items": {"type": "string"}}), None);
        }
        if LEAF_FREE_JSON.contains(&key) {
            return wrap(json!({"type": "string"}), free_json_hint(key));
        }
        wrap(json!({"type": "string"}), None)
    };
    fn build(
        gabarit: &Map<String, Value>,
        owner: &str,
        depth: i64,
        describe_depth: i64,
        optional: bool,
        leaf: &dyn Fn(&str, &[Value]) -> Value,
        wrap: &dyn Fn(Value, Option<&str>) -> Value,
    ) -> Res<Value> {
        let mut props = Map::new();
        let mut mandatory = Vec::new();
        for (key, spec) in gabarit {
            if key.starts_with('_') {
                continue;
            }
            let note_text = note(gabarit, key).map(|v| if py::truthy(Some(v)) { py::str_of(v) } else { String::new() }).unwrap_or_default();
            if note_text.contains(SYSTEM_MANAGED) {
                continue;
            }
            let mut node = if LEAF_FREE_JSON.contains(&key.as_str()) {
                leaf(key, &[])
            } else {
                match spec {
                    Value::Array(a) => leaf(key, a),
                    Value::Object(o) if o.get("schema_ref").and_then(Value::as_str).is_some() => {
                        let (reference, sub) = schema_gabarit(&py::str_of(&o["schema_ref"]), Some(owner))?;
                        let inner = build(&sub, &reference, depth + 1, describe_depth, optional, leaf, wrap)?;
                        if o.get("cardinality").and_then(Value::as_str) == Some("many") {
                            wrap(json!({"type": "array", "items": inner}), None)
                        } else {
                            wrap(inner, None)
                        }
                    }
                    Value::Object(o) => wrap(build(o, owner, depth + 1, describe_depth, optional, leaf, wrap)?, None),
                    _ => wrap(build(&Map::new(), owner, depth + 1, describe_depth, optional, leaf, wrap)?, None),
                }
            };
            let sentence = first_sentence(note(gabarit, key));
            if !sentence.is_empty() && depth < describe_depth && node.get("description").is_none() {
                let mut m = Map::new();
                m.insert("description".into(), Value::from(sentence));
                for (k, v) in node.as_object().cloned().unwrap_or_default() {
                    m.insert(k, v);
                }
                node = Value::Object(m);
            }
            props.insert(key.clone(), node);
            if is_required(Some(&Value::from(note_text))) {
                mandatory.push(Value::from(key.clone()));
            }
        }
        let required: Vec<Value> = if optional { mandatory } else { props.keys().map(|k| Value::from(k.clone())).collect() };
        Ok(json!({"type": "object", "properties": props, "required": required, "additionalProperties": false}))
    }
    let (reference, shape) = schema_gabarit(schema_name, None)?;
    build(&shape, &reference, 0, describe_depth, optional, &leaf, &wrap)
}

/// Number of union-typed parameters (type arrays or anyOf) of a JSON Schema.
#[allow(dead_code)] // kept as the mirror of the Python substrate, which uses it
pub fn count_unions(node: &Value) -> usize {
    match node {
        Value::Object(o) => {
            let own = usize::from(o.contains_key("anyOf") || matches!(o.get("type"), Some(Value::Array(_))));
            own + o.values().map(count_unions).sum::<usize>()
        }
        Value::Array(a) => a.iter().map(count_unions).sum(),
        _ => 0,
    }
}

/// `json.loads(text)`, None when Python would raise.
pub fn json_loads(text: &str) -> Option<Value> {
    serde_json::from_str(text.trim_matches(|c: char| c == ' ' || c == '\t' || c == '\n' || c == '\r')).ok()
}

/// Inverse of the projection: drop the nulls of absent optional values and decode free JSON text. Idempotent.
pub fn decode_provider_output(schema_name: &str, value: &Value) -> Res<Value> {
    fn decode_free(text: &str) -> Value {
        let stripped = text.trim();
        if stripped.starts_with('{') || stripped.starts_with('[') {
            if let Some(v) = json_loads(stripped) {
                return v;
            }
        }
        Value::from(text)
    }
    fn walk(gabarit: &Map<String, Value>, node: &Value, owner: &str) -> Res<Value> {
        let Value::Object(map) = node else { return Ok(node.clone()) };
        let mut out = Map::new();
        for (key, item) in map {
            if item.is_null() {
                continue;
            }
            let spec = gabarit.get(key);
            let decoded = match (spec, item) {
                (_, Value::String(text)) if LEAF_FREE_JSON.contains(&key.as_str()) => decode_free(text),
                (Some(Value::Object(o)), _) if o.get("schema_ref").and_then(Value::as_str).is_some() => {
                    let (reference, sub) = schema_gabarit(&py::str_of(&o["schema_ref"]), Some(owner))?;
                    match item {
                        Value::Array(elements) if o.get("cardinality").and_then(Value::as_str) == Some("many") => {
                            Value::Array(elements.iter().map(|e| walk(&sub, e, &reference)).collect::<Res<Vec<_>>>()?)
                        }
                        _ => walk(&sub, item, &reference)?,
                    }
                }
                (Some(Value::Object(o)), _) => walk(o, item, owner)?,
                _ => item.clone(),
            };
            out.insert(key.clone(), decoded);
        }
        Ok(Value::Object(out))
    }
    let (reference, shape) = schema_gabarit(schema_name, None)?;
    walk(&shape, value, &reference)
}

/// Tolerant reading of a textual answer: strict JSON first, then a fenced or surrounded JSON object; else the text.
pub fn extract_json(text: &str) -> Value {
    if let Some(v) = json_loads(text) {
        return v;
    }
    let body = text.trim();
    if body.starts_with("```") {
        let body = match body.split_once('\n') {
            Some((_, rest)) => rest,
            None => body,
        };
        let body = match body.rfind("```") {
            Some(pos) => &body[..pos],
            None => body,
        };
        if let Some(v) = json_loads(body.trim()) {
            return v;
        }
    }
    if let (Some(start), Some(end)) = (text.find('{'), text.rfind('}')) {
        if start < end {
            if let Some(v) = json_loads(&text[start..=end]) {
                return v;
            }
        }
    }
    Value::from(text)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn local_schema_references_use_the_owning_context() {
        for context in ["memory", "requirement"] {
            let owner = format!("/root/agentic/{context}/schema/{context}_candidate");
            assert_eq!(
                resolve_schema("element_ref", Some(&owner)).unwrap(),
                format!("/root/agentic/{context}/schema/element_ref")
            );
        }
        assert!(schema_reference("element_ref").is_err());
    }

    #[test]
    fn cross_context_references_require_an_absolute_address() {
        let owner = "/root/agentic/decision/schema/pilot_output";
        let reference = "/root/agentic/runtime/schema/wait_group";
        assert_eq!(resolve_schema(reference, Some(owner)).unwrap(), reference);
        assert!(resolve_schema("wait_group", Some(owner)).is_err());

        let output = provider_schema(owner, 1, "optional").unwrap();
        let expected = &output["properties"]["wait_group"]["properties"]["expected"];
        assert_eq!(expected["type"], "array");
        assert!(expected["items"]["properties"].get("ref").is_some());
    }
}
