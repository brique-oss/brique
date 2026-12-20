/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! requirement.perceive: a situated encounter, or the explicit browsing of the world, becomes a bounded view of the accessible
//! Requirements of the requested status, as evocations with the reasons they were found
//! (requirement/code/agentic_core_python/requirement_perceive.py).

use std::collections::{BTreeSet, HashMap, HashSet};

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::errors::{invalid, Res};
use crate::substrate::port::Port;
use crate::substrate::{memory, py, requirement};

pub const CAP: &str = "requirement.perceive";
const DEFAULT_LIMIT: i64 = 10;
const MAX_LIMIT: i64 = 100;
const DEFAULT_REPORT_BYTES: i64 = 8192;
/// the most candidates one search examines to fill a report: never the whole world
const SCAN: i64 = 400;
const STATUS: &str = "objective.requirement.status";
const ASSOCIATED: &str = "objective.requirement.associated_element_id";
const SEMANTIC_ROOT: &str = "objective.requirement.meaning.";
const OPS: &[&str] = &["EQ", "LIKE", "EXISTS"];
const MODES: &[&str] = &["strict", "subtree"];
const WORLD: &str = "world";

type Key = (String, String);

struct Situation {
    contexts: Vec<String>,
    mode: String,
    elements: Vec<Value>,
    filters: Vec<Value>,
    world: bool,
    statuses: Vec<String>,
    excluded: HashSet<String>,
    limit: i64,
    size: i64,
}

fn bounded_int(params: &Value, key: &str, default: i64, low: i64, high: Option<i64>) -> Res<i64> {
    let value = match params.get(key) {
        None | Some(Value::Null) => json!(default),
        Some(v) => v.clone(),
    };
    let n = value.as_i64().unwrap_or(i64::MIN);
    if !py::is_int(Some(&value)) || n < low || high.is_some_and(|h| n > h) {
        let bound = match high {
            Some(h) => format!("an integer from {low} to {h}"),
            None => "a positive integer".into(),
        };
        let mut details = Map::new();
        details.insert(key.into(), value);
        return Err(invalid(format!("{key} is {bound}"), details));
    }
    Ok(n)
}

fn unique(items: impl IntoIterator<Item = String>) -> Vec<String> {
    let mut out: Vec<String> = Vec::new();
    for item in items {
        if !out.contains(&item) {
            out.push(item);
        }
    }
    out
}

fn situation(params: &Value) -> Res<Situation> {
    let mut lists = Vec::new();
    for name in ["contexts", "elements", "semantic_filters", "exclude_requirements"] {
        lists.push(py::or(params.get(name), json!([])));
    }
    let statuses = match params.get("status") {
        None | Some(Value::Null) => json!([requirement::OPEN]),
        Some(v) => v.clone(),
    };
    lists.push(statuses);
    for (name, value) in ["contexts", "elements", "semantic_filters", "exclude_requirements", "status"].iter().zip(&lists) {
        if !value.is_array() {
            return Err(invalid(format!("{name} must be a list"), Map::new()));
        }
    }
    let list = |i: usize| lists[i].as_array().cloned().unwrap_or_default();
    let (contexts, elements, filters, excluded, statuses) = (list(0), list(1), list(2), list(3), list(4));
    if contexts.iter().any(|c| !memory::valid_context(Some(c))) {
        return Err(invalid("contexts are absolute canonical Context paths (/root/...)", crate::details! {"contexts": contexts}));
    }
    let mode = py::or(params.get("context_mode"), json!("strict"));
    if !mode.as_str().is_some_and(|m| MODES.contains(&m)) {
        return Err(invalid("context_mode is strict or subtree", crate::details! {"context_mode": mode}));
    }
    let scope = params.get("scope").cloned().unwrap_or(Value::Null);
    if !(scope.is_null() || scope == WORLD) {
        return Err(invalid("scope is world or absent", crate::details! {"scope": scope}));
    }
    if statuses.is_empty() || statuses.iter().any(|s| !s.as_str().is_some_and(|s| requirement::STATUSES.contains(&s))) {
        return Err(invalid("status is a non-empty list of open, satisfied and obsolete", crate::details! {"status": statuses}));
    }
    let elements = elements.iter().map(|e| memory::check_ref(e, requirement::ELEMENT_KINDS, "an encountered element")).collect::<Res<Vec<_>>>()?;
    let excluded = excluded.iter().map(|e| memory::check_ref(e, &["document"], "an excluded requirement")).collect::<Res<Vec<_>>>()?;
    for f in &filters {
        let path = if f.is_object() { py::str_of(f.get("path").unwrap_or(&json!(""))) } else { String::new() };
        let op = py::str_of(f.get("op").unwrap_or(&json!(""))).to_uppercase();
        if !f.is_object() || !path.starts_with(SEMANTIC_ROOT) || path.len() == SEMANTIC_ROOT.len() || !OPS.contains(&op.as_str()) {
            return Err(invalid(
                "a semantic filter is { path, op, value, match } with path under objective.requirement.meaning and op EQ, LIKE or EXISTS",
                crate::details! {"filter": f},
            ));
        }
    }
    let world = scope == WORLD;
    if contexts.is_empty() && elements.is_empty() && filters.is_empty() && !world {
        return Err(invalid("an empty situation: give contexts, elements or semantic_filters, or scope world to browse every accessible Requirement", Map::new()));
    }
    let limit = bounded_int(params, "limit", DEFAULT_LIMIT, 1, Some(MAX_LIMIT))?;
    let size = bounded_int(params, "max_report_bytes", DEFAULT_REPORT_BYTES, 1, None)?;
    Ok(Situation {
        contexts: unique(contexts.iter().map(py::str_of)),
        mode: py::str_of(&mode),
        elements,
        filters,
        world,
        statuses: unique(statuses.iter().map(py::str_of)),
        excluded: excluded.iter().map(memory::element_id).collect(),
        limit,
        size,
    })
}

fn key_of(r: &Value) -> Key {
    (py::str_of(r.get("ctx_id").unwrap_or(&Value::Null)), py::str_of(r.get("name").unwrap_or(&Value::Null)))
}

// <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

// <brique:capacity name="requirement.perceive">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    // --- #situation --------------------------------------------------------------------------------------------------
    // <brique:section id="#situation">
    let s = situation(params)?;
    let element_ids: Vec<String> = s.elements.iter().map(memory::element_id).collect();
    let situated_search = !s.contexts.is_empty() || !s.elements.is_empty();
    let mut unavailable: Vec<Value> = Vec::new();
    let mut cut = false;
    let scan = SCAN;
    let published = vec![
        json!({"path": "objective.requirement.state", "op": "EQ", "value": requirement::READY}),
        json!({"path": STATUS, "op": "EQ", "value": s.statuses, "match": "any"}),
    ];
    let mut query = |ctx_id: &str, mode: &str, extra: Vec<Value>| -> Res<Vec<Value>> {
        let mut filters = extra;
        filters.extend(published.iter().cloned());
        let out = port.call_capacity("/root/meaning.query", &json!({"ctx_id": ctx_id, "ctx_mode": mode, "filters": filters, "limit": scan}), "reflexive", None)?;
        let rows = py::list(out.get("result"));
        if rows.len() as i64 >= scan {
            cut = true; // the search stopped at its bound: what it did not examine may match
        }
        Ok(rows.into_iter().filter(|r| r.get("element_type").and_then(Value::as_str) == Some("document")).collect())
    };
    // --- #search: #situated, #associative, #semantic and #world -------------------------------------------------------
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
        let rows = guarded("context", json!(c), query(c, &s.mode, vec![]), &mut unavailable)?;
        situated.extend(rows.iter().map(key_of));
    }
    // <brique:section id="#associative">
    let mut associated: HashSet<Key> = HashSet::new();
    if !element_ids.is_empty() {
        let search = query("/root", "subtree", vec![json!({"path": ASSOCIATED, "op": "EQ", "value": element_ids, "match": "any"})]);
        associated.extend(guarded("element", json!(element_ids), search, &mut unavailable)?.iter().map(key_of));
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
        semantic.extend(guarded("semantic", json!(s.filters), query("/root", "subtree", upper), &mut unavailable)?.iter().map(key_of));
    }
    // <brique:section id="#world">
    let mut browsed: HashSet<Key> = HashSet::new();
    if s.world && !situated_search && s.filters.is_empty() {
        browsed.extend(guarded("world", json!(WORLD), query("/root", "subtree", vec![]), &mut unavailable)?.iter().map(key_of));
    }
    // --- #aggregate: #merge, #exclude, #select ---------------------------------------------------------------------------
    // <brique:section id="#aggregate">
    // <brique:section id="#merge">
    let mut matches: HashSet<Key> = if situated_search {
        let mut union: HashSet<Key> = situated.union(&associated).cloned().collect();
        if !s.filters.is_empty() {
            union.retain(|m| semantic.contains(m));
        }
        union
    } else if !s.filters.is_empty() {
        semantic.clone()
    } else {
        browsed.clone()
    };
    // <brique:section id="#exclude">
    matches.retain(|m| !s.excluded.contains(&memory::element_id(&memory::ref_of(&m.0, &m.1, "document"))));
    // <brique:section id="#select">
    let group = |m: &Key| if associated.contains(m) { 0 } else if situated.contains(m) { 1 } else { 2 };
    let mut ordered: Vec<Key> = matches.into_iter().collect();
    ordered.sort_by(|a, b| (group(a), &a.0, &a.1).cmp(&(group(b), &b.0, &b.1)));
    let mut truncated = ordered.len() as i64 > s.limit || cut;
    let selected: Vec<Key> = ordered.into_iter().take(s.limit as usize).collect();
    // #reasons: which encountered elements each selected Requirement is associated with: its own descriptor says it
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
            let ids: HashSet<String> = requirement::branch_of(&objective)
                .map(|b| py::list(b.get("associated_element_id")).iter().map(py::str_of).collect())
                .unwrap_or_default();
            holds.insert((ctx_id.clone(), name), s.elements.iter().filter(|e| ids.contains(&memory::element_id(e))).cloned().collect());
        }
    }
    // --- #evoke: the evocations and current statuses through requirement.read, within the size bound -----------------------
    // <brique:section id="#evoke">
    let mut requirements: Vec<Value> = Vec::new();
    if !selected.is_empty() {
        let refs: Vec<Value> = selected.iter().map(|m| memory::ref_of(&m.0, &m.1, "document")).collect();
        let read = port.call(requirement::READ, &json!({"requirements": refs, "depth": "evocation"}))?;
        let mut used = 0i64;
        for (m, result) in selected.iter().zip(py::list(read.get("results"))) {
            let reference = memory::ref_of(&m.0, &m.1, "document");
            if !py::truthy(result.get("ok")) {
                unavailable.push(json!({"kind": "requirement", "ref": reference, "reason": py::obj(result.get("error")).get("reason")}));
                continue;
            }
            let status = result.get("status").cloned().unwrap_or(Value::Null);
            if !status.as_str().is_some_and(|st| s.statuses.iter().any(|w| w == st)) {
                continue; // resolved since it was indexed: it no longer matches
            }
            let entry = json!({"requirement": reference, "evocation": result["content"], "status": status,
                "matched_by": {"context": situated.contains(m) || browsed.contains(m), "elements": holds.get(m).cloned().unwrap_or_default(),
                    "semantic": !s.filters.is_empty() && semantic.contains(m)}});
            used += py::dumps(&entry, py::Dumps { sort_keys: false, ensure_ascii: false, compact: false }).len() as i64;
            if used > s.size {
                truncated = true;
                break;
            }
            requirements.push(entry);
        }
    }
    Ok(obj(json!({"requirements": requirements, "truncated": truncated, "unavailable": unavailable})))
}
// </brique:capacity>
