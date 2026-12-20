/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Process-local liveness of cognitive runs (substrate/liveness.py). Deliberately NOT durable: after a crash the set is empty, so a
//! runtime that still says running/waiting names an orphan run, which is what recovery has to detect.

use std::collections::HashMap;
use std::sync::{Arc, Mutex};

use brique_wrapper::{Map, Value};

use super::event::Event;

#[derive(Default)]
struct State {
    live: HashMap<String, String>,
    order: Vec<String>,
    events: HashMap<String, Arc<Event>>,
}

static STATE: Mutex<Option<State>> = Mutex::new(None);

fn with<T>(f: impl FnOnce(&mut State) -> T) -> T {
    let mut guard = STATE.lock().unwrap_or_else(|e| e.into_inner());
    f(guard.get_or_insert_with(State::default))
}

pub fn mark_live(continuity_id: &str, run_id: &str) {
    with(|s| {
        if s.live.insert(continuity_id.into(), run_id.into()).is_none() {
            s.order.push(continuity_id.into());
        }
        s.events.entry(continuity_id.into()).or_insert_with(Event::new);
    });
}

pub fn drop_live(continuity_id: &str, run_id: &str) {
    let event = with(|s| {
        if s.live.get(continuity_id).map(String::as_str) != Some(run_id) {
            return None;
        }
        s.live.remove(continuity_id);
        s.order.retain(|c| c != continuity_id);
        s.events.remove(continuity_id)
    });
    if let Some(event) = event {
        event.set(); // an activation waiting for this run learns that it ended
    }
}

pub fn is_live(continuity_id: &str, run_id: Option<&str>) -> bool {
    match run_id {
        Some(run) if !run.is_empty() => with(|s| s.live.get(continuity_id).map(String::as_str) == Some(run)),
        _ => false,
    }
}

/// The wrapper that holds a run, as its run_id says (run_<hex>@<wrapper>); "" when it does not say.
pub fn owner_of(run_id: Option<&str>) -> String {
    run_id.and_then(|r| r.rsplit_once('@')).map(|(_, owner)| owner.to_string()).unwrap_or_default()
}

/// Is the run alive? Known here, or asked to the wrapper that holds it when that is another one. A wrapper that cannot be asked now
/// (busy, a timeout) may still hold it: the run is taken as alive, never stolen; one that answers that it does not know the run holds none.
pub fn is_alive(port: &dyn super::port::Port, continuity_id: &str, run_id: Option<&str>) -> bool {
    if is_live(continuity_id, run_id) {
        return true;
    }
    let (owner, here) = (owner_of(run_id), port.wrapper_name());
    if owner.is_empty() || here.is_empty() || owner == here {
        return false;
    }
    let asked = port.call(
        &format!("{}/runtime/liveness.{owner}", super::ids::CONTEXT),
        &brique_wrapper::json!({"continuity_id": continuity_id, "run_id": run_id}),
    );
    alive_by_answer(&asked)
}

/// What the answer of the holder says of the run. Dead only on a positive answer (review X3-13): `live` false, or
/// `not_found` (no wrapper of that name serves the question). Any other refusal says nothing about the run, which
/// stays alive and is never stolen.
fn alive_by_answer(asked: &Result<Map<String, Value>, super::errors::Fault>) -> bool {
    match asked {
        Ok(answer) => answer.get("live") != Some(&Value::Bool(false)),
        Err(f) if f.is("BusyError") || f.class == "TimeoutError" => true,
        Err(f) if f.is_agentic() => f.code.as_deref() != Some("not_found"),
        Err(_) => true,
    }
}

#[cfg(test)]
mod alive_tests {
    use super::*;
    use super::super::errors::Fault;

    fn answer(live: bool) -> Map<String, Value> {
        let mut map = Map::new();
        map.insert("live".into(), Value::Bool(live));
        map
    }

    #[test]
    fn a_run_is_dead_only_on_a_positive_answer() {
        assert!(!alive_by_answer(&Ok(answer(false))));
        assert!(!alive_by_answer(&Err(Fault::engine("not_found", "not_found", "no such wrapper", Default::default()))));
        assert!(alive_by_answer(&Ok(answer(true))));
        for (code, reason) in [("unauthorized", "capability_denied"), ("internal", "internal"), ("unavailable", "wrapper_starting")] {
            assert!(alive_by_answer(&Err(Fault::engine(code, reason, "refused", Default::default()))), "{code}/{reason}");
        }
    }
}

/// Tell a live waiting run that durable state changed (an optimization; polling is the fallback).
pub fn notify(continuity_id: &str) {
    if let Some(event) = with(|s| s.events.get(continuity_id).cloned()) {
        event.set();
    }
}

pub fn wait_change(continuity_id: &str, timeout_s: f64) {
    match with(|s| s.events.get(continuity_id).cloned()) {
        None => super::event::sleep(timeout_s),
        Some(event) => {
            event.wait(timeout_s);
            event.clear();
        }
    }
}
