/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! What the requirement capacities share (substrate/requirement.py, root/agentic/requirement/document/agentic_requirement.md): the
//! validation of a candidate and of a resolution, the descriptor and substance of a Requirement Document, and the reflexive calls on the
//! Document of one Requirement. The generic services are those of the memory substrate, reused as they are.

use brique_wrapper::{json, Map, Value};

use super::errors::{invalid, not_found, Res};
use super::port::Port;
use super::{event, memory, py};

/// The subcontext of the requirement capacities, served by the wrappers of /root/agentic.
pub const CONTEXT: &str = "/root/agentic/requirement";
#[allow(dead_code)] // kept as the mirror of the Python substrate, which uses it
pub const PREPARE: &str = "/root/agentic/requirement/requirement.prepare";
pub const EMIT: &str = "/root/agentic/requirement/requirement.emit";
pub const PERCEIVE: &str = "/root/agentic/requirement/requirement.perceive";
pub const READ: &str = "/root/agentic/requirement/requirement.read";
#[allow(dead_code)] // kept as the mirror of the Python substrate, which uses it
pub const RESOLVE: &str = "/root/agentic/requirement/requirement.resolve";
#[allow(dead_code)] // kept as the mirror of the Python substrate, which uses it
pub const CAPACITIES: &[&str] = &[PREPARE, EMIT, PERCEIVE, READ, RESOLVE];
pub const READ_DEPTHS: &[&str] = &["evocation", "description", "full"];
/// capacity, matter, document, schema, structure: existing elements only
pub const ELEMENT_KINDS: &[&str] = memory::ELEMENT_KINDS;
pub const PENDING: &str = "pending";
pub const READY: &str = "ready";
pub const OPEN: &str = "open";
pub const SATISFIED: &str = "satisfied";
pub const OBSOLETE: &str = "obsolete";
pub const STATUSES: &[&str] = &[OPEN, SATISFIED, OBSOLETE];
pub const TERMINAL: &[&str] = &[SATISFIED, OBSOLETE];
pub const EXTENSION: &str = ".requirement";
const NEED_TEXTS: &[&str] = &["situation", "need", "purpose"];
const NEED_LISTS: &[&str] = &["constraints", "expected_results"];
const MAX_EVOCATION: usize = 400;
const UNREACHABLE: &[&str] = &["context_unreachable", "unknown_context", "context_not_found"];

fn text(value: Option<&Value>) -> bool {
    value.and_then(Value::as_str).is_some_and(|s| !s.trim().is_empty())
}

fn texts(value: &Value, what: &str, non_empty: bool) -> Res<Value> {
    let Value::Array(items) = value else { return Err(invalid(format!("{what} must be a list of non-empty strings"), Map::new())) };
    if items.iter().any(|v| !text(Some(v))) {
        return Err(invalid(format!("{what} must be a list of non-empty strings"), Map::new()));
    }
    if non_empty && items.is_empty() {
        return Err(invalid(format!("{what} must not be empty"), Map::new()));
    }
    Ok(value.clone())
}

/// The need of a candidate: situation, need and purpose non-empty texts, constraints a list (possibly empty), expected_results a non-empty one.
pub fn check_need(value: &Value) -> Res<Value> {
    let Value::Object(n) = value else {
        return Err(invalid("candidate.requirement must be an object { situation, need, purpose, constraints, expected_results }", Map::new()));
    };
    let missing: Vec<&str> = NEED_TEXTS.iter().chain(NEED_LISTS).copied().filter(|k| !n.contains_key(*k)).collect();
    if !missing.is_empty() {
        return Err(invalid(format!("candidate.requirement is missing {}", missing.join(", ")), crate::details! {"missing": missing}));
    }
    for key in NEED_TEXTS {
        if !text(n.get(*key)) {
            return Err(invalid(format!("candidate.requirement.{key} must be a non-empty string"), Map::new()));
        }
    }
    Ok(json!({"situation": n["situation"], "need": n["need"], "purpose": n["purpose"],
        "constraints": texts(&n["constraints"], "candidate.requirement.constraints", false)?,
        "expected_results": texts(&n["expected_results"], "candidate.requirement.expected_results", true)?}))
}

/// The candidate, validated against requirement_candidate. Structural only: never a proof that the need is real.
pub fn check_candidate(candidate: &Value) -> Res<Value> {
    // /root/agentic/requirement/requirement.candidate.validate
    // <brique:section id="#structure">
    let Value::Object(c) = candidate else { return Err(invalid("candidate is required: a requirement_candidate object", Map::new())) };
    let missing: Vec<&str> =
        ["id", "context", "evocation", "description", "requirement", "semantic"].into_iter().filter(|k| !c.contains_key(*k)).collect();
    if !missing.is_empty() {
        return Err(invalid(format!("candidate is missing {}", missing.join(", ")), crate::details! {"missing": missing}));
    }
    // /root/agentic/requirement/requirement.candidate.validate
    // <brique:section id="#identity">
    if !memory::valid_name(c.get("id")) {
        return Err(invalid(
            "candidate.id is not a valid Brique name: lowercase letters, digits, '.', '_' and '-'",
            crate::details! {"id": c["id"]},
        ));
    }
    // /root/agentic/requirement/requirement.candidate.validate
    // <brique:section id="#context">
    // The Context is resolved by edit.create in the Capacity.
    if !memory::valid_context(c.get("context")) {
        return Err(invalid("candidate.context must be an absolute canonical Context path (/root/...)", crate::details! {"context": c["context"]}));
    }
    for key in ["evocation", "description"] {
        if !text(c.get(key)) {
            return Err(invalid(format!("candidate.{key} must be a non-empty string"), Map::new()));
        }
    }
    let evocation = c["evocation"].as_str().unwrap_or("");
    if evocation.contains('\n') || py::len(evocation) > MAX_EVOCATION {
        return Err(invalid(format!("candidate.evocation is one short line (at most {MAX_EVOCATION} characters)"), Map::new()));
    }
    let need = check_need(&c["requirement"])?;
    // /root/agentic/requirement/requirement.candidate.validate
    // <brique:section id="#associations">
    let Value::Array(associations) = py::or(c.get("associations"), json!([])) else {
        return Err(invalid("candidate.associations must be a list of element_ref", Map::new()));
    };
    let refs = associations.iter().map(|a| memory::check_ref(a, ELEMENT_KINDS, "an association")).collect::<Res<Vec<_>>>()?;
    // /root/agentic/requirement/requirement.candidate.validate
    // <brique:section id="#semantic">
    if !c["semantic"].is_object() {
        return Err(invalid("candidate.semantic must be an object of nested meanings", Map::new()));
    }
    memory::check_semantic(&c["semantic"], "semantic")?;
    Ok(json!({"id": c["id"], "context": c["context"], "evocation": evocation.trim(), "description": c["description"],
        "requirement": need, "associations": refs, "semantic": c["semantic"]}))
}

/// SHA-256 of the canonical candidate, its associations as sorted engine identities (the canonicalisation of a memory candidate).
pub fn candidate_hash(candidate: &Value) -> String {
    memory::candidate_hash(candidate)
}

/// The requirement_document descriptor of a validated candidate: pending and open.
pub fn descriptor(candidate: &Value, fingerprint: &str) -> Value {
    let name = py::str_of(&candidate["id"]);
    json!({"brique": {"kind": "document", "file": format!("document/{name}{EXTENSION}"), "ref": ""},
        "objective": {"name": name, "description": candidate["evocation"],
            "requirement": {"state": PENDING, "status": OPEN, "associated_element_id": memory::associated_ids(&py::list(candidate.get("associations"))),
                "candidate_hash": fingerprint, "meaning": candidate["semantic"]}},
        "functional": {"content_kind": "json", "source_kind": "local", "mime_type": "application/json"},
        "subjective": {}})
}

pub fn substance(candidate: &Value) -> Value {
    json!({"evocation": candidate["evocation"], "description": candidate["description"], "requirement": candidate["requirement"]})
}

/// A requirement_substance decoded from its file, or an error (Python raises ValueError).
pub fn check_substance(raw: &str) -> Res<Value> {
    if raw.trim().is_empty() {
        return Err(super::errors::Fault::bug("the substance is empty"));
    }
    let value: Value = py::json_loads(raw).map_err(|e| super::errors::Fault::other("JSONDecodeError", e))?;
    let ok = value.is_object()
        && value.get("evocation").is_some_and(Value::is_string)
        && value.get("description").is_some_and(Value::is_string)
        && value.get("requirement").is_some_and(Value::is_object);
    if !ok {
        return Err(super::errors::Fault::bug("the substance does not hold evocation, description and requirement"));
    }
    Ok(json!({"evocation": value["evocation"], "description": value["description"], "requirement": value["requirement"]}))
}

/// The objective.requirement branch of a descriptor's objective section, or None: the Document is not a Requirement.
pub fn branch_of(objective: &Value) -> Option<Value> {
    objective.get("requirement").filter(|b| b.is_object()).cloned()
}

/// A terminal status and a resolution { description, elements }: the value requirement.resolve records.
pub fn check_resolution(status: &Value, resolution: &Value) -> Res<Value> {
    if !status.as_str().is_some_and(|s| TERMINAL.contains(&s)) {
        return Err(invalid("status must be satisfied or obsolete", crate::details! {"status": status}));
    }
    if !resolution.is_object() {
        return Err(invalid("resolution is required: { description, elements }", Map::new()));
    }
    if !text(resolution.get("description")) {
        return Err(invalid("resolution.description must be a non-empty string", Map::new()));
    }
    let Value::Array(elements) = py::or(resolution.get("elements"), json!([])) else {
        return Err(invalid("resolution.elements must be a list of element_ref", Map::new()));
    };
    let refs = elements.iter().map(|e| memory::check_ref(e, ELEMENT_KINDS, "a resolution element")).collect::<Res<Vec<_>>>()?;
    Ok(json!({"description": resolution["description"], "resolved_element_id": memory::associated_ids(&refs)}))
}

// ---------------------------------------------------------------- reflexive calls on the Document of one Requirement

/// A reflexive call on the Context of the Requirement: a Context the engine cannot reach is not_found, any other error is the engine's.
pub fn reflexive(port: &dyn Port, ctx_id: &str, cap: &str, params: &Value) -> Res<Map<String, Value>> {
    match port.call_capacity(&format!("{ctx_id}/{cap}"), params, "reflexive", None) {
        // the reason decides, never the words of the message (review X3-10)
        Err(f) if f.is_agentic() && UNREACHABLE.contains(&f.reason.as_str()) => {
            Err(not_found("the Context of the Requirement is not a Context of the instance", crate::details! {"context": ctx_id}))
        }
        other => other,
    }
}

/// Is the Document found by meaning.query with this value at path? The projection is refreshed by the instance after an edit: asked
/// again for a bounded time.
pub fn discoverable(port: &dyn Port, ctx_id: &str, name: &str, path: &str, value: &str) -> Res<bool> {
    let filters = json!([{"path": "objective.name", "op": "EQ", "value": name}, {"path": path, "op": "EQ", "value": value}]);
    let deadline = event::monotonic() + 5.0;
    let mut pause = 0.02;
    loop {
        let out = port.call_capacity("/root/meaning.query", &json!({"ctx_id": ctx_id, "ctx_mode": "strict", "filters": filters, "limit": 1}), "reflexive", None)?;
        if py::list(out.get("result")).iter().any(|r| r.get("name").and_then(Value::as_str) == Some(name)) {
            return Ok(true);
        }
        if event::monotonic() >= deadline {
            return Ok(false);
        }
        event::sleep(pause);
        pause = (pause * 2.0).min(0.2);
    }
}

pub fn item(out: &Map<String, Value>) -> Value {
    py::list(out.get("result")).first().filter(|i| i.is_object()).cloned().unwrap_or(json!({}))
}
