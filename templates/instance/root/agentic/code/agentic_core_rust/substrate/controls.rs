/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Control messages (substrate/controls.py): suspend, resume, set_intention, set_pilot, delete.

// <brique:import name="/root/agentic/continuity/continuity.delete" signature="capacity" resolution="wrapper_internal">

use brique_wrapper::{json, Map, Value};

use super::cas::update;
use super::errors::{invalid, Res};
use super::ids::{MatterIds, CONTEXT};
use super::pilot_ref;
use super::port::Port;
use super::py;

pub const ACTIONS: &[&str] = &["suspend", "resume", "set_intention", "set_pilot", "delete"];
/// applied (or consumed as a functional no-op)
pub const APPLIED: &str = "applied";
/// cannot apply now, stays pending for a safe point
pub const DEFERRED: &str = "deferred";
/// continuity.delete was delegated; terminal
pub const DELETED: &str = "deleted";

pub fn parse_control(content: Option<&Value>) -> Res<(String, Value)> {
    let Some(content @ Value::Object(_)) = content else { return Err(invalid("a control message needs an object content", Map::new())) };
    let action = content.get("action").cloned().unwrap_or(Value::Null);
    let Some(name) = action.as_str().filter(|a| ACTIONS.contains(a)) else {
        return Err(invalid(format!("unknown control action {}", py::repr_of(&action)), crate::details! {"actions": ACTIONS}));
    };
    if name == "set_intention" && content.get("intention").map_or(true, Value::is_null) {
        return Err(invalid("set_intention needs content.intention", Map::new()));
    }
    if name == "set_pilot" {
        pilot_ref::normalize(content.get("pilot_ref"))?; // shape only: existence is checked when it is applied
    }
    Ok((name.to_string(), content.clone()))
}

pub fn set_intention(port: &dyn Port, continuity_id: &str, ids: &MatterIds, intention: &Value) -> Res<()> {
    update(port, &ids.continuity, continuity_id, "continuity", |mut f| {
        f["current_intention"] = intention.clone();
        Ok((Some(f), ()))
    })
}

pub fn set_pilot(port: &dyn Port, continuity_id: &str, ids: &MatterIds, reference: Option<&Value>) -> Res<()> {
    let new_ref = pilot_ref::normalize(reference)?;
    pilot_ref::ensure_exists(port, &new_ref)?;
    update(port, &ids.continuity, continuity_id, "continuity", |mut f| {
        f["pilot_ref"] = new_ref.clone();
        Ok((Some(f), ()))
    })
}

fn status(f: &Value) -> Res<String> {
    super::states::str_field(f, "status")
}

/// idle (or the owning run) -> suspended, run_id removed. Idempotent when already suspended.
pub fn suspend(port: &dyn Port, continuity_id: &str, ids: &MatterIds, allowed: &[&str], run_id: Option<&str>) -> Res<bool> {
    update(port, &ids.runtime, continuity_id, "runtime", |mut f| {
        let current = status(&f)?;
        if current == "suspended" {
            return Ok((None, true));
        }
        if !allowed.contains(&current.as_str()) || run_id.is_some_and(|r| f.get("run_id").and_then(Value::as_str) != Some(r)) {
            return Ok((None, false));
        }
        f["status"] = json!("suspended");
        f["run_id"] = Value::Null;
        Ok((Some(f), true))
    })
}

/// suspended -> idle. Outside suspended it is a consumed functional no-op (returns false).
pub fn resume(port: &dyn Port, continuity_id: &str, ids: &MatterIds) -> Res<bool> {
    update(port, &ids.runtime, continuity_id, "runtime", |mut f| {
        if status(&f)? != "suspended" {
            return Ok((None, false));
        }
        f["status"] = json!("idle");
        f["run_id"] = Value::Null;
        Ok((Some(f), true))
    })
}

fn delete(port: &dyn Port, continuity_id: &str, content: &Value) -> Res<String> {
    let cascade = py::truthy(content.get("cascade"));
    port.call(&format!("{CONTEXT}/continuity/continuity.delete"), &json!({"continuity_id": continuity_id, "cascade": cascade}))?;
    Ok(DELETED.into())
}

/// Immediate application used by mailbox.send. idle: every control; suspended: resume and delete.
pub fn apply_when_not_running(port: &dyn Port, continuity_id: &str, ids: &MatterIds, action: &str, content: &Value, status: &str) -> Res<String> {
    if status == "suspended" {
        if action == "delete" {
            return delete(port, continuity_id, content);
        }
        if action != "resume" {
            return Ok(DEFERRED.into());
        }
        resume(port, continuity_id, ids)?;
        return Ok(APPLIED.into());
    }
    if status != "idle" {
        return Ok(DEFERRED.into());
    }
    match action {
        "delete" => return delete(port, continuity_id, content),
        "suspend" => {
            suspend(port, continuity_id, ids, &["idle"], None)?;
        }
        "set_intention" => set_intention(port, continuity_id, ids, &content["intention"])?,
        "set_pilot" => set_pilot(port, continuity_id, ids, content.get("pilot_ref"))?,
        _ => {}
    }
    Ok(APPLIED.into()) // resume outside suspended is a consumed no-op
}

/// Application by the owning run at a safe point (status running or waiting).
pub fn apply_at_safe_point(port: &dyn Port, continuity_id: &str, ids: &MatterIds, run_id: &str, action: &str, content: &Value) -> Res<String> {
    match action {
        "delete" => return delete(port, continuity_id, content),
        "suspend" => {
            suspend(port, continuity_id, ids, &["running", "waiting"], Some(run_id))?;
        }
        "set_intention" => set_intention(port, continuity_id, ids, &content["intention"])?,
        "set_pilot" => set_pilot(port, continuity_id, ids, content.get("pilot_ref"))?,
        _ => {}
    }
    Ok(APPLIED.into())
}
