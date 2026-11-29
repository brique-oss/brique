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

pub fn live_run(continuity_id: &str) -> Option<String> {
    with(|s| s.live.get(continuity_id).cloned())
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
        &format!("{}/liveness.{owner}", super::ids::CONTEXT),
        &brique_wrapper::json!({"continuity_id": continuity_id, "run_id": run_id}),
    );
    match asked {
        Ok(answer) => answer.get("live") == Some(&Value::Bool(true)),
        Err(f) if f.is("BusyError") || f.class == "TimeoutError" => true,
        Err(f) if f.is_agentic() => false,
        Err(_) => true,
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

/// The table, in the order runs were marked (what the corpus records as `live`).
pub fn snapshot() -> Map<String, Value> {
    with(|s| s.order.iter().map(|c| (c.clone(), Value::from(s.live[c].clone()))).collect())
}

/// Replace the table (the replay of the corpus starts each run with the recorded one).
pub fn replace(table: &Map<String, Value>) {
    with(|s| {
        s.live.clear();
        s.order.clear();
        for (cid, run) in table {
            s.live.insert(cid.clone(), super::py::str_of(run));
            s.order.push(cid.clone());
            s.events.entry(cid.clone()).or_insert_with(Event::new);
        }
    });
}

pub fn reset() {
    with(|s| *s = State::default());
}
