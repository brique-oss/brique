/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The remote instances of a pilot (code/agentic_core_python/substrate/remote.py, /root/agentic/pilot/document/remote_instances).
//!
//! A pilot_definition names other Brique instances in remote_instances, each by its external address (@ext_<principal>[~<machine>]). An
//! intention says which instance it addresses with its field instance (local by default) and keeps its target /root/...: the dispatch
//! reference is then @ext_...:/root/... The receiving instance decides; agentic checks only that the instance is declared.
//!
//! vocabulary.query and meaning.query without instance are discovery: every instance is asked at once, each remote one waited for at most
//! limits.remote_discovery_timeout_s; the vocabularies are merged into one, the meaning rows tagged with their instance, and the answer
//! says which instances are connected.

use std::collections::BTreeMap;

use brique_wrapper::{json, Map, Value};

use super::port::Port;
use super::py;

pub const LOCAL: &str = "local";
pub const VOCABULARY_QUERY: &str = "/root/vocabulary.query";
pub const MEANING_QUERY: &str = "/root/meaning.query";
const DEFAULT_TIMEOUT_S: f64 = 5.0;
const MIN_TIMEOUT_S: f64 = 1.0;
const MAX_TIMEOUT_S: f64 = 60.0;

fn name_ok(text: &str) -> bool {
    !text.is_empty() && text.chars().all(|c| c.is_ascii_alphanumeric() || matches!(c, '_' | '.' | '-'))
}

/// @ext_<principal> or @ext_<principal>~<machine>.
pub fn valid_address(value: &Value) -> bool {
    let Some(text) = value.as_str() else { return false };
    let Some(rest) = text.strip_prefix("@ext_") else { return false };
    match rest.split_once('~') {
        Some((principal, machine)) => name_ok(principal) && name_ok(machine),
        None => name_ok(rest),
    }
}

/// The remote instances of a pilot_definition with a valid address, once each, in the declared order: (address, description).
pub fn declared(pilot: Option<&Value>) -> Vec<(String, String)> {
    let mut out: Vec<(String, String)> = Vec::new();
    let entries = pilot.and_then(|p| p.get("remote_instances")).and_then(Value::as_array).cloned().unwrap_or_default();
    for entry in entries {
        let Some(address) = entry.get("address") else { continue };
        if valid_address(address) && !out.iter().any(|(a, _)| a == address.as_str().unwrap_or("")) {
            let description = entry.get("description").and_then(Value::as_str).unwrap_or("").to_string();
            out.push((address.as_str().unwrap_or("").to_string(), description));
        }
    }
    out
}

pub fn addresses(pilot: Option<&Value>) -> Vec<String> {
    declared(pilot).into_iter().map(|(a, _)| a).collect()
}

pub fn timeout_of(pilot: Option<&Value>) -> f64 {
    match pilot.and_then(|p| p.get("limits")).and_then(|l| l.get("remote_discovery_timeout_s")) {
        Some(Value::Number(n)) => n.as_f64().map(|v| v.clamp(MIN_TIMEOUT_S, MAX_TIMEOUT_S)).unwrap_or(DEFAULT_TIMEOUT_S),
        _ => DEFAULT_TIMEOUT_S,
    }
}

pub fn instance_of(intention: &Value) -> String {
    match intention.get("instance").and_then(Value::as_str) {
        Some(text) if !text.is_empty() => text.to_string(),
        _ => LOCAL.to_string(),
    }
}

pub fn is_remote(instance: &str) -> bool {
    instance != LOCAL
}

/// The reference an intention is sent to: its target on the local instance, @ext_...:<target> on another.
pub fn dispatch_ref(target: &str, instance: &str) -> String {
    if is_remote(instance) { format!("{instance}:{target}") } else { target.to_string() }
}

/// The instances a discovery intention asks (every one without instance, the one it names otherwise), or None when it is not a discovery
/// over instances.
pub fn discovery_instances(intention: &Value, remote: &[String]) -> Option<Vec<String>> {
    let target = intention.get("target_capacity").and_then(Value::as_str).unwrap_or("");
    if remote.is_empty() || (target != VOCABULARY_QUERY && target != MEANING_QUERY) {
        return None;
    }
    if py::truthy(intention.get("instance")) {
        return Some(vec![py::str_of(&intention["instance"])]);
    }
    let mut all = vec![LOCAL.to_string()];
    all.extend(remote.iter().cloned());
    Some(all)
}

/// Why the instance of an intention is not acceptable, or None.
pub fn instance_error(intention: &Value, remote: &[String]) -> Option<String> {
    let value = match intention.get("instance") {
        None | Some(Value::Null) => return None,
        Some(v) => v,
    };
    if value.as_str() == Some(LOCAL) {
        return None;
    }
    match value.as_str() {
        Some(text) if !text.is_empty() => {
            if remote.iter().any(|r| r == text) {
                None
            } else {
                let mut known = vec![LOCAL.to_string()];
                known.extend(remote.iter().cloned());
                Some(format!("instance {} is neither local nor a remote instance of the pilot_definition ({})", py::repr_str(text), known.join(", ")))
            }
        }
        _ => Some("instance must be local or the address of a remote instance of the pilot_definition".into()),
    }
}

/// The object schema of one intention in the structured output (optional style: the array itself; nullable style: inside its anyOf).
fn intention_item(schema: &mut Value) -> Option<&mut Map<String, Value>> {
    let node = schema.get_mut("properties")?.get_mut("intentions")?;
    let node = if node.get("items").is_some() { node } else { node.get_mut("anyOf")?.get_mut(0)? };
    node.get_mut("items")?.as_object_mut()
}

/// The structured output asked of the model: the field instance of an intention only for a pilot that declares remote instances.
pub fn output_schema(mut schema: Value, pilot: Option<&Value>) -> Value {
    if !declared(pilot).is_empty() {
        return schema;
    }
    if let Some(item) = intention_item(&mut schema) {
        if let Some(Value::Object(props)) = item.get_mut("properties") {
            props.shift_remove("instance");
        }
        if let Some(Value::Array(required)) = item.get_mut("required") {
            required.retain(|k| k.as_str() != Some("instance"));
        }
    }
    schema
}

// ------------------------------------------------------------------ discovery

/// (instance, payload when it answered, reason when it did not).
pub type Answer = (String, Option<Map<String, Value>>, Option<String>);

/// Ask these instances at once, each in a thread of its own; every call is bounded by its own budget: a remote instance that does not
/// answer within timeout_s is not connected (timeout), the local one keeps the ordinary budget of a call (local_timeout). The calls are
/// made through the caller's port, as Python makes them from its own task.
pub fn ask_all(port: &dyn Port, target: &str, params: &Value, to_type: &str, instances: &[String], timeout_s: f64,
               local_timeout: Option<f64>) -> Vec<Answer> {
    std::thread::scope(|scope| {
        let handles: Vec<_> = instances
            .iter()
            .map(|instance| {
                let reference = dispatch_ref(target, instance);
                let timeout = if is_remote(instance) { Some(timeout_s) } else { local_timeout };
                scope.spawn(move || port.call_capacity_response(&reference, params, to_type, timeout, None))
            })
            .collect();
        instances
            .iter()
            .zip(handles)
            .map(|(instance, handle)| answer_of(instance.clone(), target, handle.join().map_err(|_| ())))
            .collect()
    })
}

fn answer_of(instance: String, target: &str, got: Result<super::errors::Res<Map<String, Value>>, ()>) -> Answer {
    let response = match got {
        Err(()) => return (instance, None, Some("unavailable".into())), // the thread of the call failed
        Ok(Err(f)) if f.class == "TimeoutError" => return (instance, None, Some("timeout".into())),
        Ok(Err(f)) => return (instance, None, Some(f.code.clone().filter(|c| !c.is_empty()).unwrap_or_else(|| "unavailable".into()))),
        Ok(Ok(r)) => r,
    };
    if response.get("status").and_then(Value::as_str) == Some("ok") {
        let payload = response.get("payload").and_then(Value::as_object).cloned().unwrap_or_default();
        return (instance, Some(payload), None);
    }
    let code = response.get("error").and_then(|e| e.get("code")).filter(|c| py::truthy(Some(c))).map(py::str_of).unwrap_or_else(|| "unavailable".into());
    if target == VOCABULARY_QUERY && code == "not_found" {
        let mut empty = Map::new();
        empty.insert("vocabulary".into(), json!({})); // the branch does not exist there: an empty vocabulary, not a failure
        return (instance, Some(empty), None);
    }
    (instance, None, Some(code))
}

fn sort_key(value: &Value) -> String {
    match value {
        Value::String(s) => s.clone(),
        other => py::dumps(other, py::Dumps { sort_keys: true, ensure_ascii: false, compact: false }),
    }
}

fn unique_sorted(values: Vec<Value>) -> Value {
    let mut unique: BTreeMap<String, Value> = BTreeMap::new();
    for v in values {
        unique.insert(sort_key(&v), v); // the last of equal values wins, as a Python dict comprehension does
    }
    Value::Array(unique.into_values().collect())
}

fn merge(a: Value, b: Value) -> Value {
    match (a, b) {
        (Value::Object(mut a), Value::Object(b)) => {
            for (key, value) in b {
                let merged = match a.get(&key) {
                    Some(existing) => merge(existing.clone(), value),
                    None => value,
                };
                a.insert(key, merged);
            }
            Value::Object(a)
        }
        (a, b) => {
            let mut values = match a { Value::Array(v) => v, other => vec![other] };
            values.extend(match b { Value::Array(v) => v, other => vec![other] });
            unique_sorted(values)
        }
    }
}

fn normalize(value: Value) -> Value {
    match value {
        Value::Object(map) => Value::Object(map.into_iter().map(|(k, v)| (k, normalize(v))).collect()),
        Value::Array(values) => unique_sorted(values),
        other => other,
    }
}

/// One vocabulary: the same nested paths, under each path the union of the values, sorted, without duplicates.
pub fn merge_vocabulary(vocabularies: Vec<Value>) -> Value {
    let mut merged = json!({});
    for vocabulary in vocabularies {
        if vocabulary.is_object() {
            merged = merge(merged, vocabulary);
        }
    }
    normalize(merged)
}

pub fn connection(answers: &[Answer]) -> (Vec<String>, Map<String, Value>) {
    let connected = answers.iter().filter(|(_, p, _)| p.is_some()).map(|(i, _, _)| i.clone()).collect();
    let mut not_connected = Map::new();
    for (instance, payload, reason) in answers {
        if payload.is_none() {
            not_connected.insert(instance.clone(), json!(reason.clone().unwrap_or_default()));
        }
    }
    (connected, not_connected)
}

/// The one canonical Response the pilot receives for a discovery over every instance.
pub fn discovery_response(target: &str, params: &Value, answers: &[Answer]) -> Value {
    let (connected, not_connected) = connection(answers);
    if connected.is_empty() {
        return json!({"status": "error", "error": {"origin": "agentic", "code": "unavailable", "message": "no instance answered the discovery",
                                                   "details": {"not_connected": not_connected}}});
    }
    let answered: Vec<(&String, &Map<String, Value>)> = answers.iter().filter_map(|(i, p, _)| p.as_ref().map(|p| (i, p))).collect();
    let mut payload = Map::new();
    if target == VOCABULARY_QUERY {
        payload.insert("axis".into(), params.get("axis").cloned().unwrap_or(Value::Null));
        payload.insert("path".into(), params.get("path").cloned().unwrap_or(Value::Null));
        let vocabularies = answered.iter().map(|(_, p)| p.get("vocabulary").cloned().unwrap_or(Value::Null)).collect();
        payload.insert("vocabulary".into(), merge_vocabulary(vocabularies));
    } else {
        let mut rows = Vec::new();
        for (instance, p) in &answered {
            for row in py::list(p.get("result")) {
                if let Value::Object(mut row) = row {
                    row.insert("instance".into(), json!(instance));
                    rows.push(Value::Object(row));
                }
            }
        }
        payload.insert("result".into(), Value::Array(rows));
        let truncated: Vec<Value> = answered.iter().filter(|(_, p)| py::truthy(p.get("truncated"))).map(|(i, _)| json!(i)).collect();
        if !truncated.is_empty() {
            payload.insert("truncated".into(), Value::Array(truncated));
        }
    }
    payload.insert("connected".into(), json!(connected));
    payload.insert("not_connected".into(), Value::Object(not_connected));
    json!({"status": "ok", "payload": payload})
}

/// The stable part of the system text that names the remote instances, or None without any.
pub fn section(pilot: Option<&Value>) -> Option<String> {
    let entries = declared(pilot);
    if entries.is_empty() {
        return None;
    }
    let mut lines = vec!["## Remote instances".to_string(), "Besides the instance where you run (local), you may reach these instances:".to_string()];
    for (address, description) in &entries {
        lines.push(if description.is_empty() { format!("- {address}") } else { format!("- {address}: {description}") });
    }
    lines.push("An intention addresses the local instance unless it says otherwise with its field instance (local or one of these addresses); \
its target_capacity stays /root/... on that instance, never an @ext_ address.".into());
    lines.push("vocabulary.query and meaning.query without instance ask every instance: the vocabulary comes back merged, every meaning.query row \
carries its instance, and the answer lists connected and not_connected instances. To use what a row names, address its ctx_id with its instance.".into());
    lines.push("The instance that receives an intention decides it: what it refuses answers unauthorized or not_found, and an empty answer from \
another instance proves nothing.".into());
    Some(lines.join("\n"))
}

#[cfg(test)]
mod tests {
    //! The same expectations as tests/contract/remote_scenarios.py of the Python implementation.
    use super::*;

    const PEER: &str = "@ext_peer";

    fn ok(payload: Value) -> Answer {
        (String::new(), payload.as_object().cloned(), None)
    }

    #[test]
    fn an_address_is_an_external_principal_name() {
        for good in ["@ext_peer", "@ext_alice~desk", "@ext_a.b-c_d"] {
            assert!(valid_address(&json!(good)), "{good}");
        }
        for bad in [json!("local"), json!("ext_peer"), json!("@ext_"), json!("@ext_peer:/root"), json!("@ext_a/b"), json!("@ext_a~"), json!(7)] {
            assert!(!valid_address(&bad), "{bad}");
        }
        let pilot = json!({"remote_instances": [{"address": PEER}, {"address": PEER}, {"address": "bad"}]});
        assert_eq!(addresses(Some(&pilot)), vec![PEER.to_string()]);
        assert_eq!(timeout_of(Some(&json!({"limits": {"remote_discovery_timeout_s": 600}}))), 60.0);
        assert_eq!(timeout_of(Some(&json!({}))), 5.0);
    }

    #[test]
    fn an_instance_is_local_or_declared() {
        let remote = vec![PEER.to_string()];
        assert_eq!(instance_error(&json!({"instance": PEER}), &remote), None);
        assert_eq!(instance_error(&json!({"instance": "local"}), &[]), None);
        assert_eq!(instance_error(&json!({}), &[]), None);
        assert_eq!(instance_error(&json!({"instance": PEER}), &[]).unwrap(),
                   "instance '@ext_peer' is neither local nor a remote instance of the pilot_definition (local)");
        assert_eq!(dispatch_ref("/root/tools/echo", PEER), "@ext_peer:/root/tools/echo");
        assert_eq!(dispatch_ref("/root/tools/echo", LOCAL), "/root/tools/echo");
        let discovery = json!({"target_capacity": VOCABULARY_QUERY});
        assert_eq!(discovery_instances(&discovery, &remote), Some(vec![LOCAL.to_string(), PEER.to_string()]));
        assert_eq!(discovery_instances(&discovery, &[]), None);
        assert_eq!(discovery_instances(&json!({"target_capacity": MEANING_QUERY, "instance": PEER}), &remote), Some(vec![PEER.to_string()]));
    }

    #[test]
    fn discovery_merges_the_vocabulary_and_tags_the_rows() {
        let local = json!({"reasoning": {"method": ["deduction"]}});
        let peer = json!({"reasoning": {"method": ["constraint_resolution", "deduction"]}, "planning": {"method": ["decomposition"]}});
        let mut a = ok(json!({"vocabulary": local}));
        a.0 = LOCAL.into();
        let mut b = ok(json!({"vocabulary": peer}));
        b.0 = PEER.into();
        let slow: Answer = ("@ext_slow".into(), None, Some("timeout".into()));
        let response = discovery_response(VOCABULARY_QUERY, &json!({"axis": "objective", "path": "cognition"}), &[a, b, slow.clone()]);
        assert_eq!(py::canonical(&response["payload"]),
                   py::canonical(&json!({"axis": "objective", "path": "cognition",
                       "vocabulary": {"planning": {"method": ["decomposition"]}, "reasoning": {"method": ["constraint_resolution", "deduction"]}},
                       "connected": ["local", PEER], "not_connected": {"@ext_slow": "timeout"}})));
        let keys: Vec<&String> = response["payload"].as_object().unwrap().keys().collect();
        assert_eq!(keys, ["axis", "path", "vocabulary", "connected", "not_connected"]); // the order Python gives

        let row = json!({"ctx_id": "/root/reasoning/prolog", "element_type": "capacity", "name": "logic.solve"});
        let mut l = ok(json!({"result": [{"ctx_id": "/root/reasoning/prolog", "element_type": "capacity", "name": "local.solve"}]}));
        l.0 = LOCAL.into();
        let mut p = ok(json!({"result": [row], "truncated": true}));
        p.0 = PEER.into();
        let rows = discovery_response(MEANING_QUERY, &json!({}), &[l, p, slow]);
        let tagged: Vec<(String, String)> = py::list(rows["payload"].get("result")).iter().map(|r| (py::str_of(&r["instance"]), py::str_of(&r["name"]))).collect();
        assert_eq!(tagged, vec![("local".into(), "local.solve".into()), (PEER.into(), "logic.solve".into())]);
        assert_eq!(rows["payload"]["result"][1]["ctx_id"], json!("/root/reasoning/prolog"));
        assert_eq!(rows["payload"]["truncated"], json!([PEER]));
    }

    #[test]
    fn no_instance_answered_is_an_error_and_merging_is_deterministic() {
        let answers: Vec<Answer> = vec![("local".into(), None, Some("unavailable".into())), (PEER.into(), None, Some("timeout".into()))];
        let response = discovery_response(VOCABULARY_QUERY, &json!({}), &answers);
        assert_eq!(response["status"], json!("error"));
        assert_eq!(response["error"]["details"]["not_connected"], json!({"local": "unavailable", PEER: "timeout"}));
        let (a, b) = (json!({"x": {"y": ["b", "a"]}}), json!({"x": {"y": ["c", "a"], "z": ["d"]}}));
        assert_eq!(merge_vocabulary(vec![a.clone(), b.clone()]), merge_vocabulary(vec![b.clone(), a.clone()]));
        assert_eq!(merge_vocabulary(vec![a, b]), json!({"x": {"y": ["a", "b", "c"], "z": ["d"]}}));
    }

    #[test]
    fn the_answer_of_an_instance() {
        let timeout = super::super::errors::Fault::other("TimeoutError", "");
        assert_eq!(answer_of(PEER.into(), VOCABULARY_QUERY, Ok(Err(timeout))).2.as_deref(), Some("timeout"));
        let absent = json!({"status": "error", "error": {"code": "not_found"}}).as_object().cloned().unwrap();
        assert_eq!(answer_of(PEER.into(), VOCABULARY_QUERY, Ok(Ok(absent.clone()))).1.unwrap()["vocabulary"], json!({})); // an empty branch
        assert_eq!(answer_of(PEER.into(), MEANING_QUERY, Ok(Ok(absent))).2.as_deref(), Some("not_found"));
        let refused = json!({"status": "error", "error": {"code": "unauthorized"}}).as_object().cloned().unwrap();
        assert_eq!(answer_of(PEER.into(), VOCABULARY_QUERY, Ok(Ok(refused))).2.as_deref(), Some("unauthorized"));
    }

    #[test]
    fn the_section_and_the_schema_without_remote_instances() {
        assert_eq!(section(Some(&json!({}))), None);
        let pilot = json!({"remote_instances": [{"address": PEER, "description": "the instance @ext_peer"}]});
        let text = section(Some(&pilot)).unwrap();
        assert!(text.starts_with("## Remote instances\nBesides the instance where you run (local), you may reach these instances:\n- @ext_peer: the instance @ext_peer\n"));
        let schema = json!({"properties": {"intentions": {"anyOf": [{"type": "array", "items": {"type": "object",
            "properties": {"target_capacity": {}, "instance": {}}, "required": ["target_capacity", "instance"]}}, {"type": "null"}]}}});
        let without = output_schema(schema.clone(), Some(&json!({})));
        assert_eq!(without["properties"]["intentions"]["anyOf"][0]["items"]["required"], json!(["target_capacity"]));
        assert!(without["properties"]["intentions"]["anyOf"][0]["items"]["properties"].get("instance").is_none());
        assert_eq!(output_schema(schema.clone(), Some(&pilot)), schema);
    }
}
