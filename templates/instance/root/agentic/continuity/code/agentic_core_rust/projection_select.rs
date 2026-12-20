use std::collections::{HashMap, HashSet};

use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::substrate::continuity_store::size_of;
use crate::substrate::errors::{invalid, Res};
use crate::substrate::ids::check_continuity_id;
use crate::substrate::jsonschema::{py_eq, py_in};
use crate::substrate::kinds::{has, BUDGET_PROTECTED_KINDS, PINNED_KINDS};
use crate::substrate::port::Port;
use crate::substrate::py;
use crate::substrate::schemas::validate_value;

pub const CAP: &str = "projection.select";

fn kind_of(m: &Value) -> Option<&str> {
    m.get("kind").and_then(Value::as_str)
}

// <brique:capacity name="projection.select">
// <brique:section id="#root">
pub fn run(_port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let definition = &params["effective_projection"];
    validate_value("projection_definition", definition)?;
    let groups: Vec<(String, Vec<Value>)> = serde_json::from_value(params["sources"].clone()).map_err(|_| invalid("sources must be ordered continuity/message pairs", Map::new()))?;
    let sizes: HashMap<String, usize> = serde_json::from_value(params["sizes"].clone()).map_err(|_| invalid("sizes must be non-negative integer message sizes", Map::new()))?;
    let budget = &params["budget"];
    if !budget.is_null() && !(py::is_int(Some(budget)) && budget.as_i64().unwrap_or(0) > 0) {
        return Err(invalid("budget must be a positive integer", Map::new()));
    }
    // <brique:section id="#select_messages">
    let selected = groups.into_iter().map(|(g, msgs)| {
        let unpinned: Vec<Value> = msgs.into_iter().filter(|m| !has(PINNED_KINDS, kind_of(m))).collect();
        (g, select(&unpinned, definition))
    }).collect();
    // <brique:section id="#fit_budget">
    let (selected, omitted) = apply_budget(selected, budget.as_i64(), &sizes, &cid);
    Ok(obj(json!({"messages": selected, "omitted_count": omitted})))
}
// </brique:capacity>


fn as_list(value: Option<&Value>) -> Option<Vec<Value>> {
    match value {
        None | Some(Value::Null) => None,
        Some(Value::Array(a)) => Some(a.clone()),
        Some(other) => Some(vec![other.clone()]),
    }
}

fn number(v: Option<&Value>) -> f64 {
    v.and_then(Value::as_f64).unwrap_or(0.0)
}

/// Filter, select and order by canonical seq. No interpretation of the content.
pub fn select(messages: &[Value], d: &Value) -> Vec<Value> {
    let include = d.get("include_kinds").cloned().unwrap_or(Value::Null);
    let exclude = py::list(d.get("exclude_kinds"));
    let (senders, targets) = (as_list(d.get("from")), as_list(d.get("to")));
    let ids = d.get("message_ids").cloned().unwrap_or(Value::Null);
    let wanted_corr = py::obj(d.get("correlation"));
    let mut out = Vec::new();
    // <brique:section id="#filter">
    // <brique:section id="#order">
    for m in messages {
        let kind = m.get("kind").cloned().unwrap_or(Value::Null);
        if py::truthy(Some(&include)) && !py_in(&kind, &py::list(Some(&include))) {
            continue;
        }
        if py_in(&kind, &exclude) {
            continue;
        }
        if senders.as_ref().is_some_and(|s| !py_in(m.get("from").unwrap_or(&Value::Null), s)) {
            continue;
        }
        if targets.as_ref().is_some_and(|t| !py_in(m.get("to").unwrap_or(&Value::Null), t)) {
            continue;
        }
        if d.get("min_seq").is_some_and(|v| !v.is_null()) && number(m.get("seq")) < number(d.get("min_seq")) {
            continue;
        }
        if d.get("max_seq").is_some_and(|v| !v.is_null()) && number(m.get("seq")) > number(d.get("max_seq")) {
            continue;
        }
        if py::truthy(Some(&ids)) && !py_in(m.get("id").unwrap_or(&Value::Null), &py::list(Some(&ids))) {
            continue;
        }
        let corr = py::obj(m.get("correlation"));
        if wanted_corr.iter().any(|(k, v)| !py_eq(corr.get(k).unwrap_or(&Value::Null), v)) {
            continue;
        }
        out.push(m.clone());
    }
    // <brique:section id="#select">
    let limit = d.get("limit").filter(|l| !l.is_null()).and_then(Value::as_i64);
    let selection = py::or(d.get("selection"), json!("all"));
    match limit {
        Some(limit) if selection == "first" => out.truncate(limit.max(0) as usize),
        Some(0) => out.clear(),
        Some(limit) => {
            let keep = limit.max(0) as usize;
            if out.len() > keep {
                out = out.split_off(out.len() - keep);
            }
        }
        None => {}
    }
    out
}

/// Reduce the selection deterministically: drop the oldest messages until the size fits (a protected kind is counted, never dropped).
pub fn apply_budget(
    selected: Vec<(String, Vec<Value>)>,
    budget: Option<i64>,
    sizes: &HashMap<String, usize>,
    own_cid: &str,
) -> (Vec<(String, Vec<Value>)>, usize) {
    let Some(budget) = budget else { return (selected, 0) };
    let size = |group: &str, m: &Value| -> i64 {
        let id = py::str_of(m.get("id").unwrap_or(&Value::Null));
        let key = if group == own_cid { id } else { format!("{group}\u{0}{id}") };
        sizes.get(&key).copied().unwrap_or_else(|| size_of(m)) as i64
    };
    let mut candidates: Vec<(i64, usize, usize)> = Vec::new();
    for (i, (_, msgs)) in selected.iter().enumerate() {
        for (j, m) in msgs.iter().enumerate() {
            candidates.push((m.get("seq").and_then(py::int_of).unwrap_or(0), i, j));
        }
    }
    candidates.sort();
    // <brique:section id="#measure">
    let mut total: i64 = selected.iter().map(|(g, msgs)| msgs.iter().map(|m| size(g, m)).sum::<i64>()).sum();
    let mut dropped: HashSet<(usize, usize)> = HashSet::new();
    // <brique:section id="#reduce">
    for (_, i, j) in candidates {
        if total <= budget {
            break;
        }
        let m = &selected[i].1[j];
        if has(BUDGET_PROTECTED_KINDS, kind_of(m)) {
            continue; // the summary of a succession stays: the reduction goes on with the next oldest
        }
        dropped.insert((i, j));
        total -= size(&selected[i].0, m);
    }
    let count = dropped.len();
    let kept = selected
        .into_iter()
        .enumerate()
        .map(|(i, (g, msgs))| (g, msgs.into_iter().enumerate().filter(|(j, _)| !dropped.contains(&(i, *j))).map(|(_, m)| m).collect()))
        .collect();
    (kept, count)
}
