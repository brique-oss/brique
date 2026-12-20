/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! memory.perceive: a situated encounter becomes a bounded view of its accessible ready memories, as evocations with the reasons they
//! were found (memory/code/agentic_core_python/memory_perceive.py).

use std::collections::{BTreeSet, HashMap, HashSet};

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{invalid, Res};
use crate::substrate::port::Port;
use crate::substrate::{memory, py};

pub const CAP: &str = "memory.perceive";
const DEFAULT_LIMIT: i64 = 10;
const MAX_LIMIT: i64 = 100;
const DEFAULT_REPORT_BYTES: i64 = 8192;
/// the most candidates one search examines to fill a report: never the whole memory
const SCAN: i64 = 400;
const ASSOCIATED: &str = "objective.memory.associated_element_id";
const SEMANTIC_ROOT: &str = "objective.memory.meaning.";
const OPS: &[&str] = &["EQ", "LIKE", "EXISTS"];

type Key = (String, String);

struct Situation {
    contexts: Vec<String>,
    elements: Vec<Value>,
    filters: Vec<Value>,
    excluded: HashSet<String>,
    limit: i64,
    size: i64,
}

fn situation(params: &Value) -> Res<Situation> {
    let mut lists = Vec::new();
    for name in ["contexts", "elements", "semantic_filters", "exclude_memories"] {
        match py::or(params.get(name), json!([])) {
            Value::Array(a) => lists.push(a),
            _ => return Err(invalid(format!("{name} must be a list"), Map::new())),
        }
    }
    let (contexts, elements, filters, excluded) = (lists[0].clone(), lists[1].clone(), lists[2].clone(), lists[3].clone());
    if contexts.iter().any(|c| !memory::valid_context(Some(c))) {
        return Err(invalid("contexts are absolute canonical Context paths (/root/...)", crate::details! {"contexts": contexts}));
    }
    let elements = elements.iter().map(|e| memory::check_ref(e, memory::ASSOCIATION_KINDS, "an encountered element")).collect::<Res<Vec<_>>>()?;
    let excluded = excluded.iter().map(|e| memory::check_ref(e, &["document"], "an excluded memory")).collect::<Res<Vec<_>>>()?;
    for f in &filters {
        let path = py::str_of(f.get("path").unwrap_or(&json!("")));
        let op = py::str_of(f.get("op").unwrap_or(&json!(""))).to_uppercase();
        if !f.is_object() || !path.starts_with(SEMANTIC_ROOT) || !OPS.contains(&op.as_str()) {
            return Err(invalid(
                "a semantic filter is { path, op, value, match } with path under objective.memory.meaning and op EQ, LIKE or EXISTS",
                crate::details! {"filter": f},
            ));
        }
    }
    if contexts.is_empty() && elements.is_empty() && filters.is_empty() {
        return Err(invalid("an empty situation: give contexts, elements or semantic_filters (an empty one would search the whole memory)", Map::new()));
    }
    let limit = match params.get("limit") {
        None | Some(Value::Null) => json!(DEFAULT_LIMIT),
        Some(v) => v.clone(),
    };
    if !py::is_int(Some(&limit)) || !(1..=MAX_LIMIT).contains(&limit.as_i64().unwrap_or(0)) {
        return Err(invalid(format!("limit is an integer from 1 to {MAX_LIMIT}"), crate::details! {"limit": limit}));
    }
    let size = match params.get("max_report_bytes") {
        None | Some(Value::Null) => json!(DEFAULT_REPORT_BYTES),
        Some(v) => v.clone(),
    };
    if !py::is_int(Some(&size)) || size.as_i64().unwrap_or(0) < 1 {
        return Err(invalid("max_report_bytes is a positive integer", crate::details! {"max_report_bytes": size}));
    }
    let mut unique = Vec::new();
    for c in contexts.iter().map(py::str_of) {
        if !unique.contains(&c) {
            unique.push(c);
        }
    }
    Ok(Situation {
        contexts: unique,
        elements,
        filters,
        excluded: excluded.iter().map(memory::element_id).collect(),
        limit: limit.as_i64().unwrap_or(DEFAULT_LIMIT),
        size: size.as_i64().unwrap_or(DEFAULT_REPORT_BYTES),
    })
}

fn query(port: &dyn Port, ctx_id: &str, mode: &str, filters: Vec<Value>) -> Res<Vec<Value>> {
    let mut all = filters;
    all.push(json!({"path": "objective.memory.state", "op": "EQ", "value": memory::READY}));
    let out = port.call_capacity("/root/meaning.query", &json!({"ctx_id": ctx_id, "ctx_mode": mode, "filters": all, "limit": SCAN}), "reflexive", None)?;
    Ok(py::list(out.get("result")).into_iter().filter(|r| r.get("element_type").and_then(Value::as_str) == Some("document")).collect())
}

fn key_of(r: &Value) -> Key {
    (py::str_of(r.get("ctx_id").unwrap_or(&Value::Null)), py::str_of(r.get("name").unwrap_or(&Value::Null)))
}

// <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

// <brique:capacity name="memory.perceive">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #situation --------------------------------------------------------------------------------------------------
    // <brique:section id="#situation">
    let s = situation(params)?;
    let element_ids: Vec<String> = s.elements.iter().map(memory::element_id).collect();
    let mut unavailable: Vec<Value> = Vec::new();
    // --- #search: #situated, #associative and #semantic ---------------------------------------------------------------
    let guarded = |kind: &str, reference: Value, search: Res<Vec<Value>>, unavailable: &mut Vec<Value>| -> Res<Vec<Value>> {
        match search {
            Err(f) if f.is_agentic() => {
                unavailable.push(json!({"kind": kind, "ref": reference, "reason": f.reason}));
                Ok(Vec::new())
            }
            other => other,
        }
    };
    // <brique:section id="#search">
    // <brique:section id="#situated">
    let mut situated: HashSet<Key> = HashSet::new();
    for c in &s.contexts {
        let rows = guarded("context", json!(c), query(port, c, "strict", vec![]), &mut unavailable)?;
        situated.extend(rows.iter().map(key_of));
    }
    // <brique:section id="#associative">
    let mut associated: HashSet<Key> = HashSet::new();
    if !element_ids.is_empty() {
        let rows = guarded(
            "element",
            json!(element_ids),
            query(port, "/root", "subtree", vec![json!({"path": ASSOCIATED, "op": "EQ", "value": element_ids, "match": "any"})]),
            &mut unavailable,
        )?;
        associated.extend(rows.iter().map(key_of));
    }
    // <brique:section id="#semantic">
    let mut semantic: HashSet<Key> = HashSet::new();
    if !s.filters.is_empty() {
        let upper: Vec<Value> = s
            .filters
            .iter()
            .map(|f| {
                let mut f = f.clone();
                f["op"] = json!(py::str_of(&f["op"]).to_uppercase());
                f
            })
            .collect();
        let rows = guarded("semantic", json!(s.filters), query(port, "/root", "subtree", upper), &mut unavailable)?;
        semantic.extend(rows.iter().map(key_of));
    }
    // --- #aggregate: #merge, #exclude, #select ---------------------------------------------------------------------------
    // <brique:section id="#aggregate">
    // <brique:section id="#merge">
    let mut matches: HashSet<Key> =
        if !s.contexts.is_empty() || !s.elements.is_empty() { situated.union(&associated).cloned().collect() } else { semantic.clone() };
    if !s.filters.is_empty() && (!s.contexts.is_empty() || !s.elements.is_empty()) {
        matches.retain(|m| semantic.contains(m));
    }
    // <brique:section id="#exclude">
    matches.retain(|m| !s.excluded.contains(&memory::element_id(&memory::ref_of(&m.0, &m.1, "document"))));
    // <brique:section id="#select">
    let group = |m: &Key| if associated.contains(m) { 0 } else if situated.contains(m) { 1 } else { 2 };
    let mut ordered: Vec<Key> = matches.into_iter().collect();
    ordered.sort_by(|a, b| (group(a), &a.0, &a.1).cmp(&(group(b), &b.0, &b.1)));
    let mut truncated = ordered.len() as i64 > s.limit;
    let selected: Vec<Key> = ordered.into_iter().take(s.limit as usize).collect();
    // which encountered elements each selected memory is associated with: its own descriptor says it
    // <brique:section id="#reasons">
    let mut holds: HashMap<Key, Vec<Value>> = HashMap::new();
    let contexts: BTreeSet<String> = selected.iter().filter(|m| associated.contains(*m)).map(|m| m.0.clone()).collect();
    for ctx_id in contexts {
        let names: Vec<String> = selected.iter().filter(|m| m.0 == ctx_id && associated.contains(*m)).map(|m| m.1.clone()).collect();
        let objectives = match memory::read_objectives(port, &ctx_id, &names) {
            Err(f) if f.is_agentic() => HashMap::new(),
            other => other?,
        };
        for name in names {
            let objective = objectives.get(&name).map(|(_, o)| o.clone()).unwrap_or(Value::Null);
            let ids: HashSet<String> = memory::memory_branch(&json!({"objective": objective}))
                .map(|b| py::list(b.get("associated_element_id")).iter().map(py::str_of).collect())
                .unwrap_or_default();
            holds.insert((ctx_id.clone(), name), s.elements.iter().filter(|e| ids.contains(&memory::element_id(e))).cloned().collect());
        }
    }
    // --- #related: the ready memories that revise, contradict or complement the selected ones (agentic_memory section 93) ---
    // <brique:section id="#related">
    let (related, missed) = memory::related_by(port, &selected, SCAN);
    unavailable.extend(missed);
    // --- #evoke: the evocations through memory.read, within the size bound ------------------------------------------------
    // <brique:section id="#evoke">
    let mut memories: Vec<Value> = Vec::new();
    if !selected.is_empty() {
        let refs: Vec<Value> = selected.iter().map(|m| memory::ref_of(&m.0, &m.1, "document")).collect();
        let read = port.call(memory::READ, &json!({"memories": refs, "depth": "evocation"}))?;
        let mut used = 0i64;
        for (m, result) in selected.iter().zip(py::list(read.get("results"))) {
            let reference = memory::ref_of(&m.0, &m.1, "document");
            if !py::truthy(result.get("ok")) {
                unavailable.push(json!({"kind": "memory", "ref": reference, "reason": py::obj(result.get("error")).get("reason")}));
                continue;
            }
            let mut entry = json!({"memory": reference, "evocation": result["content"],
                "matched_by": {"context": situated.contains(m), "elements": holds.get(m).cloned().unwrap_or_default(),
                    "semantic": !s.filters.is_empty() && semantic.contains(m)}});
            if let Some(Value::Object(extra)) = related.get(m) {
                for (key, value) in extra {
                    entry[key.as_str()] = value.clone();
                }
            }
            used += py::dumps(&entry, py::Dumps { sort_keys: false, ensure_ascii: false, compact: false }).len() as i64;
            if used > s.size && !memories.is_empty() {
                truncated = true;
                break;
            }
            memories.push(entry);
        }
    }
    Ok(obj(json!({"memories": memories, "truncated": truncated, "unavailable": unavailable})))
}
// </brique:capacity>
