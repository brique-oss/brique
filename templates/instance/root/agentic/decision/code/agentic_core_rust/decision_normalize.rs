/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::collections::{HashMap, HashSet};

use brique_wrapper::{json, Map, Value};

use crate::substrate::errors::Res;
use crate::substrate::families::family_of;
use crate::substrate::port::Port;
use crate::substrate::{memory, py};

pub const CAP: &str = "decision.normalize";

// <brique:capacity name="decision.normalize">
// <brique:section id="#root">
pub fn run(_port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let used: HashSet<String> = py::list(params.get("used_intention_ids")).iter().map(py::str_of).collect();
    let mut repairs = Vec::new();
    let output = normalize_output(&params["pilot"], &params["output"], &used, Some(&mut repairs));
    let mut payload = Map::new();
    payload.insert("output".into(), output);
    payload.insert("repairs".into(), json!(repairs));
    Ok(payload)
}
// </brique:capacity>

const SUCCESSION_EXCLUSIVE: &[&str] = &["intentions", "wait_group", "messages", "projection_request"];

pub(crate) fn summary_ok(summary: Option<&Value>) -> bool {
    summary.is_some_and(|s| (s.is_string() || s.is_object()) && py::truthy(Some(s)))
}

/// A succession stands alone: with a summary the rest is set aside, without one the succession is set aside.
fn succession_alone(output: &Map<String, Value>, repairs: &mut Option<&mut Vec<Value>>) -> Map<String, Value> {
    let succession = output.get("succession").filter(|s| !s.is_null());
    let others: Vec<&str> = SUCCESSION_EXCLUSIVE.iter().copied().filter(|k| py::truthy(output.get(*k))).collect();
    let Some(succession) = succession.filter(|_| !others.is_empty()) else { return output.clone() };
    let mut out: Map<String, Value> =
        output.iter().filter(|(k, _)| !SUCCESSION_EXCLUSIVE.contains(&k.as_str()) && k.as_str() != "succession").map(|(k, v)| (k.clone(), v.clone())).collect();
    if summary_ok(succession.get("summary")) {
        out.insert("succession".into(), succession.clone());
        if let Some(r) = repairs.as_deref_mut() {
            r.push(json!({"kind": "succession_alone", "kept": "succession", "dropped": others}));
        }
    } else {
        for key in &others {
            out.insert(key.to_string(), output[*key].clone());
        }
        if let Some(r) = repairs.as_deref_mut() {
            r.push(json!({"kind": "succession_alone", "kept": "work", "dropped": ["succession"]}));
        }
    }
    out
}

fn launch_waits(params: &Value) -> bool {
    let has_message = params.get("message").is_some_and(|m| !m.is_null());
    match params.get("wait") {
        Some(Value::Bool(w)) => *w && has_message,
        _ => py::truthy(params.get("parent_id")) && has_message,
    }
}

pub(crate) fn known_families(pilot: &Value) -> Map<String, Value> {
    let mut known = Map::new();
    for c in memory::known_capacities(pilot) {
        known.insert(py::str_of(c.get("ref").unwrap_or(&Value::Null)), py::or(c.get("target_type"), json!("user")));
    }
    known
}

/// What is mechanical is the code's, not the model's: identifiers and families are written here. Each repair is appended to `repairs`.
pub fn normalize_output(pilot: &Value, output: &Value, used_ids: &HashSet<String>, mut repairs: Option<&mut Vec<Value>>) -> Value {
    let Value::Object(output) = output else { return output.clone() };
    let mut out = succession_alone(output, &mut repairs);
    if !out.get("intentions").is_some_and(Value::is_array) {
        if let Some(Value::Object(group)) = out.get("wait_group") {
            if !py::truthy(group.get("expected")) {
                out.shift_remove("wait_group");
                if let Some(r) = repairs.as_deref_mut() {
                    r.push(json!({"kind": "empty_wait_group_dropped"}));
                }
            }
        }
        return Value::Object(out);
    }
    let mut taken: HashSet<String> = used_ids.clone();
    let mut renamed: HashMap<String, String> = HashMap::new();
    let mut intentions = out["intentions"].as_array().cloned().unwrap_or_default();
    for intention in intentions.iter_mut() {
        // first the identifiers the model wrote: a taken one is renamed
        let Some(original) = intention.get("id").and_then(Value::as_str).filter(|i| !i.trim().is_empty()).map(String::from) else { continue };
        if !intention.is_object() {
            continue;
        }
        if taken.contains(&original) {
            let mut suffix = 2;
            while taken.contains(&format!("{original}_{suffix}")) {
                suffix += 1;
            }
            let new = format!("{original}_{suffix}");
            intention["id"] = json!(new);
            renamed.entry(original.clone()).or_insert(new.clone());
            if let Some(r) = repairs.as_deref_mut() {
                r.push(json!({"kind": "id_renamed", "from": original, "to": new}));
            }
        }
        taken.insert(py::str_of(&intention["id"]));
    }
    let mut counter = 0;
    for intention in intentions.iter_mut() {
        // then the missing ones, in what is left
        if intention.is_object() && !intention.get("id").and_then(Value::as_str).is_some_and(|i| !i.trim().is_empty()) {
            counter += 1;
            while taken.contains(&format!("i{counter}")) {
                counter += 1;
            }
            intention["id"] = json!(format!("i{counter}"));
            taken.insert(format!("i{counter}"));
        }
    }
    if let Some(Value::Object(group)) = out.get("wait_group").cloned() {
        if let Some(Value::Array(expected)) = group.get("expected") {
            let ids: Vec<Value> = intentions.iter().filter(|i| i.is_object()).map(|i| i.get("id").cloned().unwrap_or(Value::Null)).collect();
            // A pilot launched with a task answers its launch with its result: waiting for "its continuity" is waiting for that intention.
            let mut launches: Vec<(Value, usize)> = Vec::new();
            for (index, i) in intentions.iter().enumerate() {
                let is_launch = i.is_object()
                    && py::str_of(i.get("target_capacity").unwrap_or(&json!(""))).ends_with("/pilot.launch")
                    && i.get("parameters").is_some_and(Value::is_object)
                    && launch_waits(&i["parameters"]);
                if is_launch {
                    let key = i["parameters"].get("continuity_id").cloned().unwrap_or(Value::Null);
                    match launches.iter_mut().find(|(k, _)| *k == key) {
                        Some(entry) => entry.1 = index,
                        None => launches.push((key, index)),
                    }
                }
            }
            let mut kept = Vec::new();
            for item in expected {
                if item.is_object() && item.get("type").and_then(Value::as_str) == Some("continuity") {
                    if let Some((_, index)) = launches.iter().find(|(k, _)| Some(k) == item.get("ref")) {
                        if let Some(r) = repairs.as_deref_mut() {
                            r.push(json!({"kind": "continuity_wait_is_the_launch", "continuity": item["ref"], "intention": intentions[*index].get("id")}));
                        }
                        intentions[*index]["await_response"] = json!(true); // its answer is what the group waits for
                        continue;
                    }
                }
                let mut item = item.clone();
                let intention_item = match item.get("type") {
                    None => true,
                    Some(t) => t.as_str() == Some("intention"),
                };
                if item.is_object() && intention_item {
                    let original = item.get("ref").cloned().unwrap_or(Value::Null);
                    let r = original.as_str().and_then(|o| renamed.get(o)).map(|n| json!(n)).unwrap_or(original.clone());
                    if !ids.contains(&r) {
                        if let Some(rep) = repairs.as_deref_mut() {
                            rep.push(json!({"kind": "expected_dropped", "ref": original}));
                        }
                        continue; // it designates no intention of this output
                    }
                    item["ref"] = r;
                }
                kept.push(item);
            }
            let any_awaited = intentions.iter().any(|i| i.is_object() && i.get("await_response") == Some(&Value::Bool(true)));
            if kept.is_empty() && !any_awaited {
                out.shift_remove("wait_group"); // nothing to wait for: a wait group over nothing is no wait at all
                if let Some(r) = repairs.as_deref_mut() {
                    r.push(json!({"kind": "empty_wait_group_dropped"}));
                }
            } else if let Some(Value::Object(g)) = out.get_mut("wait_group") {
                g.insert("expected".into(), Value::Array(kept));
            }
        }
    }
    let known = known_families(pilot);
    for intention in intentions.iter_mut() {
        if let Some(target) = intention.get("target_capacity").and_then(Value::as_str).map(String::from) {
            if let Some(certain) = family_of(&target, &known) {
                let written = intention.get("target_type").cloned().filter(|w| !w.is_null());
                if let (Some(r), Some(w)) = (repairs.as_deref_mut(), &written) {
                    if *w != json!(certain) {
                        r.push(json!({"kind": "family_corrected", "capacity": target, "wrote": w, "set": certain}));
                    }
                }
                intention["target_type"] = json!(certain);
            }
        }
        if intention.is_object() && !py::truthy(intention.get("target_type")) {
            intention["target_type"] = json!("user"); // a capacity the code does not know is the architect's: user
        }
    }
    out.insert("intentions".into(), Value::Array(intentions));
    Value::Object(out)
}
