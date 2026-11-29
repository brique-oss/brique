/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The conformance replay: every run of the corpus root/agentic/vectors/agentic_conformance.json.gz, recorded from the Python
//! implementation, is run again here against a port that serves the recorded answers. The Rust implementation must make the same calls
//! with the same arguments, and give the same outcome.
//!
//! Each scenario starts from the state of a fresh process. The runs a test started itself, and the runs a capacity started without
//! waiting (a wake), are replayed in the order they started, each with the liveness table, the cache of continuities and the fixed sources
//! it found when it started. A run that a capacity awaited (call_capacity) is replayed inside that call. Within a run the calls are
//! matched by method and arguments, in any order (a gather runs them together). A scenario whose runs overlapped in time ("concurrent")
//! is replayed the same way, and counted apart: the interleaving of its runs decided the order of their calls.
//!
//! AGENTIC_REPLAY_ONLY=<text> keeps the scenarios whose test name holds the text; AGENTIC_REPLAY_SHOW=<n> prints the first n failures.

use std::collections::HashMap;
use std::io::Read;
use std::sync::{Arc, Mutex};

use brique_wrapper::{json, Map, Value};

use crate::capacities;
use crate::substrate::errors::{Fault, Res};
use crate::substrate::ids::{set_source, FixedSource};
use crate::substrate::port::{Guard, LinesView, MatterView, OnRefused, Port, SharedPort, StructureView};
use crate::substrate::{self, continuity_store, liveness, py};

const MISMATCH: &str = "ReplayMismatch";

/// The bounds a test shortens to a real time (a wait group that expires in 50 ms, a launch bounded at 200 ms): how many times the
/// capacity looked again before the bound depends on the speed of the machine that recorded it. Such a scenario is replayed and counted
/// apart, like the scenarios the recorder found unstable: the unit tests of each side check it.
const REAL_TIME_BOUNDS: &[&str] = &["pilot_activate.WAIT_TIMEOUT_S", "pilot_launch.LAUNCH_WAIT_TIMEOUT_S", "memory_memorize.INDEX_WAIT_S",
    "requirement_emit.INDEX_WAIT_S", "requirement_resolve.INDEX_WAIT_S"];

fn corpus() -> Value {
    let path = std::path::Path::new(env!("CARGO_MANIFEST_DIR")).join("../../vectors/agentic_conformance.json.gz");
    let file = std::fs::File::open(&path).unwrap_or_else(|e| panic!("{}: {e}", path.display()));
    let mut text = String::new();
    flate2::read::GzDecoder::new(file).read_to_string(&mut text).expect("corpus");
    serde_json::from_str(&text).expect("corpus json")
}

#[derive(Default)]
struct Outcome {
    /// what differed, the first difference of each run
    failures: Vec<String>,
    /// a run of a capacity this implementation does not have
    incomplete: bool,
    /// payloads or arguments equal but for the order of their keys
    order: Vec<String>,
}

struct Scenario {
    runs: Vec<Value>,
    consumed: Mutex<HashMap<usize, Vec<bool>>>,
    /// run -> the index after the last call made
    cursor: Mutex<HashMap<(usize, bool), usize>>,
    /// the handlers of the wakes that stayed refused, with their error: run when the run that woke returns
    refused: Mutex<Vec<(OnRefused, Value)>>,
    /// the work started beside each run, in threads of its own: joined when the run returns
    threads: Mutex<HashMap<usize, Vec<std::thread::JoinHandle<()>>>>,
    /// run -> the calls made and answered (a call that awaited a run is done when that run is): what a call waiting for its turn waits for
    done: Mutex<HashMap<usize, Vec<bool>>>,
    /// run -> how many pieces of work run beside it now
    others: Mutex<HashMap<usize, usize>>,
    /// told at each call made: a call that waits for its turn looks again
    turn: std::sync::Condvar,
    outcome: Mutex<Outcome>,
}

impl Scenario {
    /// Was this run awaited by a call made beside its parent (the mailbox.send of the delivery of an awaited invocation)?
    fn started_beside(&self, run: usize) -> bool {
        let r = &self.runs[run];
        match (r["parent"].as_u64(), r["inline_in_call"].as_u64()) {
            (Some(parent), Some(call)) => self.runs[parent as usize]["calls"][call as usize].get("beside") == Some(&Value::Bool(true)),
            _ => false,
        }
    }

    fn fail(&self, run: usize, text: String) {
        let mut o = self.outcome.lock().unwrap();
        let capacity = self.runs[run]["capacity"].as_str().unwrap_or("?").to_string();
        o.failures.push(format!("run {run} ({capacity}): {text}"));
    }
}

struct RunPort {
    scenario: Arc<Scenario>,
    run: usize,
    from_cap: String,
    /// the port of work that runs beside the capacity (an awaited invocation, the handler of a refused wake): its calls keep their
    /// own place in the recording
    background: bool,
}



fn ordered_text(v: &Value) -> String {
    serde_json::to_string(v).unwrap_or_default()
}

/// Equal as Python compares them: 5 == 5.0 for the numbers of a timeout.
fn same_args(method: &str, recorded: &Value, made: &Value) -> bool {
    let (Some(r), Some(m)) = (recorded.as_object(), made.as_object()) else { return recorded == made };
    if r.len() != m.len() {
        return false;
    }
    r.iter().all(|(k, v)| match m.get(k) {
        None => false,
        Some(w) if (k == "timeout_s" || k == "busy_attempts") && v.is_number() && w.is_number() => v.as_f64() == w.as_f64(),
        Some(w) if k == "on_refused" => (v.is_null()) == (w.is_null()),
        Some(w) => v == w || (method == "matter_read_many" && v == w),
    })
}

fn fault_of(error: &Value) -> Fault {
    let class = error.get("type").and_then(Value::as_str).unwrap_or("Exception").to_string();
    let message = py::str_of(error.get("message").unwrap_or(&json!("")));
    match error.get("code") {
        Some(code) if !code.is_null() => Fault {
            class,
            code: Some(py::str_of(code)),
            reason: error.get("reason").map(py::str_of).unwrap_or_default(),
            message,
            details: py::obj(error.get("details")),
        },
        _ => Fault::other(&class, message),
    }
}

fn view(value: &Value) -> MatterView {
    MatterView {
        matter_id: py::str_of(&value["matter_id"]),
        content: value["content"].clone(),
        descriptor: value["descriptor"].clone(),
        brique: value["brique"].clone(),
        revision: value["revision"].as_i64().unwrap_or(0),
    }
}

impl RunPort {
    /// The recorded answer of the call of this run with this method and these arguments: the first one not yet made after the last one
    /// made, else the first one not yet made (calls run together by a gather come in any order).
    /// The index the next call of this method with these arguments would take, without taking it.
    fn peek(&self, method: &str, args: &Value) -> Option<usize> {
        let calls = self.scenario.runs[self.run]["calls"].as_array().cloned().unwrap_or_default();
        let consumed = self.scenario.consumed.lock().unwrap();
        let used = consumed.get(&self.run).cloned().unwrap_or_else(|| vec![false; calls.len()]);
        let cursor = self.scenario.cursor.lock().unwrap().get(&(self.run, self.background)).copied().unwrap_or(0);
        let fits = |j: usize| !used[j] && self.mine(&calls[j]) && calls[j]["method"] == method && same_args(method, &calls[j]["args"], args);
        (cursor..calls.len()).find(|&j| fits(j)).or_else(|| (0..cursor).find(|&j| fits(j)))
    }

    /// A recorded call made by this side: the run itself, or the work it started beside it.
    fn mine(&self, call: &Value) -> bool {
        if call.get("by").is_some() {
            return true; // a call of the test or of the fake engine: either side may meet it
        }
        if self.scenario.started_beside(self.run) {
            return true; // a run awaited by work beside its parent: all its calls are made beside, by itself
        }
        (call.get("beside") == Some(&Value::Bool(true))) == self.background
    }

    /// The calls of this run are made in the order of the recording, whoever makes them (the capacity, the work it started beside it):
    /// a call waits, a bounded time, until the recorded calls before it are made.
    fn take_turn(&self, index: Option<usize>) {
        let Some(index) = index else { return };
        let deadline = std::time::Instant::now() + std::time::Duration::from_millis(1000);
        let calls = &self.scenario.runs[self.run]["calls"];
        let mut consumed = self.scenario.consumed.lock().unwrap();
        loop {
            let used = self.scenario.done.lock().unwrap().get(&self.run).cloned().unwrap_or_default();
            let others_run = *self.scenario.others.lock().unwrap().get(&self.run).unwrap_or(&0) > 0;
            // the calls of the other side recorded before this one: the work beside the run waits for the run, the run for that work
            let waiting = others_run
                && (0..index).any(|j| {
                    let beside = calls[j].get("beside") == Some(&Value::Bool(true)) && !self.scenario.started_beside(self.run);
                    !used.get(j).copied().unwrap_or(false) && calls[j].get("by").is_none() && beside != self.background
                });
            let now = std::time::Instant::now();
            if !waiting || now >= deadline {
                return;
            }
            consumed = self.scenario.turn.wait_timeout(consumed, deadline - now).unwrap().0;
        }
    }

    fn answer(&self, method: &str, args: Value) -> Res<Value> {
        let next = self.peek(method, &args);
        self.take_turn(next);
        let calls = self.scenario.runs[self.run]["calls"].as_array().cloned().unwrap_or_default();
        let found = {
            let mut consumed = self.scenario.consumed.lock().unwrap();
            let used = consumed.entry(self.run).or_insert_with(|| vec![false; calls.len()]);
            let cursor = self.scenario.cursor.lock().unwrap().get(&(self.run, self.background)).copied().unwrap_or(0);
            let fits = |j: usize| !used[j] && self.mine(&calls[j]) && calls[j]["method"] == method && same_args(method, &calls[j]["args"], &args);
            let found = (cursor..calls.len()).find(|&j| fits(j)).or_else(|| (0..cursor).find(|&j| fits(j)));
            match found {
                Some(j) => {
                    used[j] = true;
                    // the fake engine recorded this call a second time (a wake as a fire_and_forget, ...): the same call
                    let mut child_call = j;
                    let mut k = j + 1;
                    while k < calls.len() && !used[k] && calls[k].get("by").and_then(Value::as_str) == Some("fake") {
                        used[k] = true;
                        if calls[k]["method"] == "call_capacity" {
                            child_call = k;
                        }
                        k += 1;
                    }
                    self.scenario.cursor.lock().unwrap().insert((self.run, self.background), k);
                    self.scenario.turn.notify_all();
                    Ok((j, child_call))
                }
                None => {
                    let next = (0..calls.len()).find(|&j| !used[j]).map(|j| ordered_text(&json!({"method": calls[j]["method"], "args": calls[j]["args"]})));
                    Err(format!("unexpected call {method} {}\n      next recorded: {}", ordered_text(&args), next.unwrap_or_else(|| "nothing".into())))
                }
            }
        };
        let (j, child_call) = match found {
            Ok(found) => found,
            Err(text) => {
                self.scenario.fail(self.run, text.clone());
                return Err(Fault::other(MISMATCH, text));
            }
        };
        if ordered_text(&calls[j]["args"]) != ordered_text(&args) && args.get("on_refused").is_none() {
            self.scenario.outcome.lock().unwrap().order.push(format!("{method} {}", ordered_text(&args)));
        }
        // a run this call awaited is replayed inside it
        if matches!(method, "call_capacity" | "call_capacity_response") {
            let child = self.scenario.runs.iter().position(|r| {
                r["parent"].as_u64() == Some(self.run as u64) && r["inline_in_call"].as_u64() == Some(child_call as u64)
            });
            if let Some(child) = child {
                execute(&self.scenario, child);
            }
            // the capacity it called was the test's (the plan of a Capacity pilot): the calls that test code made inside it are its own,
            // and the runs they awaited are replayed with them
            let mut k = child_call + 1;
            loop {
                let taken = {
                    let mut consumed = self.scenario.consumed.lock().unwrap();
                    let used = consumed.entry(self.run).or_insert_with(|| vec![false; calls.len()]);
                    if k < calls.len() && !used[k] && calls[k].get("by").and_then(Value::as_str) == Some("test") {
                        used[k] = true;
                        true
                    } else {
                        false
                    }
                };
                if !taken {
                    break;
                }
                let child = self.scenario.runs.iter().position(|r| r["parent"].as_u64() == Some(self.run as u64) && r["inline_in_call"].as_u64() == Some(k as u64));
                if let Some(child) = child {
                    execute(&self.scenario, child);
                }
                k += 1;
            }
        }
        {
            let mut done = self.scenario.done.lock().unwrap();
            let marks = done.entry(self.run).or_insert_with(|| vec![false; calls.len()]);
            for k in j..=child_call.max(j) {
                marks[k] = true;
            }
        }
        self.scenario.turn.notify_all();
        let call = &calls[j];
        match call.get("error") {
            Some(error) => Err(fault_of(error)),
            None => Ok(call.get("result").cloned().unwrap_or(Value::Null)),
        }
    }
}

impl Port for RunPort {
    fn from_cap(&self) -> String {
        self.from_cap.clone()
    }
    fn for_capacity(&self, cap: &str) -> SharedPort {
        Arc::new(RunPort { scenario: self.scenario.clone(), run: self.run, from_cap: cap.into(), background: true })
    }
    fn spawn(&self, _first: (&str, Value), job: Box<dyn FnOnce() + Send>) {
        // a thread of its own, as in the wrapper; its calls take their turn in the order of the recording
        let scenario = self.scenario.clone();
        let run = self.run;
        *scenario.others.lock().unwrap().entry(run).or_insert(0) += 1;
        let handle = std::thread::spawn(move || {
            job();
            *scenario.others.lock().unwrap().entry(run).or_insert(1) -= 1;
            scenario.turn.notify_all();
        });
        self.scenario.threads.lock().unwrap().entry(run).or_default().push(handle);
    }
    fn intention_id(&self) -> Option<String> {
        None
    }
    fn keepalive(&self) -> Guard {
        Box::new(())
    }
    fn yielding(&self) -> Guard {
        Box::new(())
    }
    fn matter_read(&self, matter_id: &str, context: Option<&str>) -> Res<MatterView> {
        Ok(view(&self.answer("matter_read", json!({"matter_id": matter_id, "context": context}))?))
    }
    fn matter_read_text(&self, context: &str, matter_id: &str) -> Res<String> {
        Ok(py::str_of(&self.answer("matter_read_text", json!({"context": context, "matter_id": matter_id}))?))
    }
    fn matter_read_many(&self, matter_ids: &[String]) -> Res<Vec<MatterView>> {
        Ok(py::list(Some(&self.answer("matter_read_many", json!({"matter_ids": matter_ids}))?)).iter().map(view).collect())
    }
    fn matter_stat(&self, matter_id: &str) -> Res<(i64, i64)> {
        let out = self.answer("matter_stat", json!({"matter_id": matter_id}))?;
        Ok((out[0].as_i64().unwrap_or(0), out[1].as_i64().unwrap_or(0)))
    }
    fn matter_create_empty(&self, matter_id: &str, descriptor: &Value) -> Res<i64> {
        Ok(self.answer("matter_create_empty", json!({"matter_id": matter_id, "descriptor": descriptor}))?.as_i64().unwrap_or(0))
    }
    fn matter_read_lines(&self, matter_id: &str, offset: i64, length: i64) -> Res<LinesView> {
        let out = self.answer("matter_read_lines", json!({"matter_id": matter_id, "offset": offset, "length": length}))?;
        Ok(LinesView {
            lines: py::list(out.get("lines")),
            total_lines: out["total_lines"].as_i64().unwrap_or(0),
            revision: out["revision"].as_i64().unwrap_or(0),
            offset: out["offset"].as_i64().unwrap_or(0),
        })
    }
    fn matter_append_lines(&self, matter_id: &str, lines: &[Value], expected_line_count: i64) -> Res<i64> {
        let out = self.answer("matter_append_lines", json!({"matter_id": matter_id, "lines": lines, "expected_line_count": expected_line_count}))?;
        Ok(out.as_i64().unwrap_or(0))
    }
    fn matter_objective(&self, matter_id: &str, context: Option<&str>) -> Res<Map<String, Value>> {
        Ok(py::obj(Some(&self.answer("matter_objective", json!({"matter_id": matter_id, "context": context}))?)))
    }
    fn matter_exists(&self, matter_id: &str, context: Option<&str>) -> Res<bool> {
        Ok(self.answer("matter_exists", json!({"matter_id": matter_id, "context": context}))? == Value::Bool(true))
    }
    fn matter_create(&self, matter_id: &str, descriptor: &Value, content: &Value) -> Res<i64> {
        Ok(self.answer("matter_create", json!({"matter_id": matter_id, "matter": descriptor, "content": content}))?.as_i64().unwrap_or(0))
    }
    fn matter_write(&self, matter_id: &str, content: &Value, expected_revision: Option<i64>) -> Res<i64> {
        let out = self.answer("matter_write", json!({"matter_id": matter_id, "content": content, "expected_revision": expected_revision}))?;
        Ok(out.as_i64().unwrap_or(0))
    }
    fn matter_delete(&self, matter_id: &str) -> Res<()> {
        self.answer("matter_delete", json!({"matter_id": matter_id})).map(|_| ())
    }
    fn structure_read(&self, structure_id: &str) -> Res<StructureView> {
        let out = self.answer("structure_read", json!({"structure_id": structure_id}))?;
        Ok(StructureView {
            structure_id: py::str_of(&out["structure_id"]),
            functional: out["functional"].clone(),
            brique: out["brique"].clone(),
            revision: out["revision"].as_i64().unwrap_or(0),
        })
    }
    fn structure_patch(&self, structure_id: &str, semantic_patch: &Value, expected_revision: i64) -> Res<i64> {
        let out = self.answer(
            "structure_patch",
            json!({"structure_id": structure_id, "semantic_patch": semantic_patch, "expected_revision": expected_revision}),
        )?;
        Ok(out.as_i64().unwrap_or(0))
    }
    fn call_capacity(&self, reference: &str, params: &Value, to_type: &str, timeout_s: Option<f64>) -> Res<Map<String, Value>> {
        let out = self.answer("call_capacity", json!({"ref": reference, "params": params, "to_type": to_type, "timeout_s": timeout_s}))?;
        Ok(py::obj(Some(&out)))
    }
    fn call_capacity_response(
        &self,
        reference: &str,
        params: &Value,
        to_type: &str,
        timeout_s: Option<f64>,
        busy_attempts: Option<i64>,
    ) -> Res<Map<String, Value>> {
        let out = self.answer(
            "call_capacity_response",
            json!({"ref": reference, "params": params, "to_type": to_type, "timeout_s": timeout_s, "busy_attempts": busy_attempts}),
        )?;
        Ok(py::obj(Some(&out)))
    }
    fn wake(&self, reference: &str, params: &Value, on_refused: Option<OnRefused>) -> Res<()> {
        let callable = if on_refused.is_some() { json!("<callable>") } else { Value::Null };
        self.answer("wake", json!({"ref": reference, "params": params, "on_refused": callable}))?;
        let calls = &self.scenario.runs[self.run]["calls"];
        let index = self.scenario.cursor.lock().unwrap().get(&(self.run, self.background)).copied().unwrap_or(0);
        // the wake just matched is the last call made before the cursor that is a wake
        let recorded = (0..index).rev().map(|j| &calls[j]).find(|c| c["method"] == "wake");
        if let (Some(handler), Some(error)) = (on_refused, recorded.and_then(|c| c.get("refused_with"))) {
            self.scenario.refused.lock().unwrap().push((handler, error.clone()));
        }
        Ok(())
    }
    fn file_read(&self, path: &str) -> Res<String> {
        Ok(py::str_of(&self.answer("file_read", json!({"path": path}))?))
    }
    fn file_write(&self, path: &str, value: &Value) -> Res<()> {
        self.answer("file_write", json!({"path": path, "value": value})).map(|_| ())
    }
    fn fire_and_forget(&self, reference: &str, params: &Value, to_type: &str) -> Res<()> {
        self.answer("fire_and_forget", json!({"ref": reference, "params": params, "to_type": to_type})).map(|_| ())
    }
}

/// The form of the outcome the corpus records.
fn recorded_form(result: &Res<Map<String, Value>>) -> Value {
    match result {
        Ok(payload) => json!({"ok": payload}),
        Err(f) if f.is_agentic() => {
            json!({"error": {"type": f.class, "code": f.code, "reason": f.reason, "details": f.details, "message": f.message}})
        }
        Err(f) => json!({"error": {"type": f.class, "message": f.message}}),
    }
}

fn same_outcome(recorded: &Value, made: &Value) -> bool {
    if let Some(ok) = recorded.get("ok") {
        return made.get("ok") == Some(ok);
    }
    let (r, m) = (&recorded["error"], &made["error"]);
    if m.is_null() {
        return false;
    }
    if r.get("code").map_or(true, Value::is_null) {
        // not an AgenticError: the engine answers the generic failure, whatever the exception
        return m.get("code").map_or(true, Value::is_null);
    }
    let reason_ok = r.get("reason").map_or(true, |reason| m.get("reason") == Some(reason));
    r["type"] == m["type"] && r["code"] == m["code"] && reason_ok && py::obj(r.get("details")) == py::obj(m.get("details")) && r["message"] == m["message"]
}

fn execute(scenario: &Arc<Scenario>, index: usize) {
    let run = &scenario.runs[index];
    let name = run["capacity"].as_str().unwrap_or("");
    let Some(capacity) = capacities::find(name) else {
        scenario.outcome.lock().unwrap().incomplete = true;
        return;
    };
    let recorded = &run["outcome"];
    if recorded["error"]["type"] == "CancelledError" {
        return; // a cancelled task: nothing a thread reproduces
    }
    if std::env::var("AGENTIC_REPLAY_TRACE").is_ok() {
        eprintln!("  run {index} {name} starts, cache {:?}", continuity_store::snapshot());
    }
    let port = RunPort { scenario: scenario.clone(), run: index, from_cap: py::str_of(&run["from_cap"]), background: false };
    let result = capacity(&port, &run["params"]);
    // what this run started beside it ends before the run is judged
    loop {
        let handles = scenario.threads.lock().unwrap().remove(&index).unwrap_or_default();
        if handles.is_empty() {
            break;
        }
        for handle in handles {
            let _ = handle.join();
        }
    }
    if run["parent"].is_null() {
        let handlers: Vec<(OnRefused, Value)> = std::mem::take(&mut *scenario.refused.lock().unwrap());
        for (handler, error) in handlers {
            handler(error);
        }
    }
    if let Err(f) = &result {
        if f.class == MISMATCH {
            return; // already reported
        }
    }
    let made = recorded_form(&result);
    if !same_outcome(recorded, &made) {
        scenario.fail(index, format!("outcome\n      recorded: {}\n      made:     {}", ordered_text(recorded), ordered_text(&made)));
        return;
    }
    if made.get("ok").is_some() && ordered_text(recorded) != ordered_text(&made) {
        scenario.outcome.lock().unwrap().order.push(format!("outcome of {name}: {}", ordered_text(&made)));
    }
    let calls = run["calls"].as_array().map(Vec::len).unwrap_or(0);
    let consumed = scenario.consumed.lock().unwrap().get(&index).cloned().unwrap_or_else(|| vec![false; calls]);
    // a call the test made inside the run is not the capacity's to make (a test that wraps a method passes the capacity's own on)
    let missing: Vec<usize> = (0..calls).filter(|&j| !consumed[j] && run["calls"][j].get("by").and_then(Value::as_str) != Some("test")).collect();
    if !missing.is_empty() {
        let first = &run["calls"][missing[0]];
        scenario.fail(index, format!("{} recorded calls not made, first {} {}", missing.len(), first["method"], ordered_text(&first["args"])));
    }
}

fn replay(runs: Vec<Value>) -> Outcome {
    substrate::reset();
    crate::pilot_activate::reset();
    substrate::event::NO_WAIT.store(true, std::sync::atomic::Ordering::Relaxed);
    let scenario = Arc::new(Scenario {
        runs,
        consumed: Mutex::new(HashMap::new()),
        cursor: Mutex::new(HashMap::new()),
        refused: Mutex::new(Vec::new()),
        threads: Mutex::new(HashMap::new()),
        done: Mutex::new(HashMap::new()),
        others: Mutex::new(HashMap::new()),
        turn: std::sync::Condvar::new(),
        outcome: Mutex::new(Outcome::default()),
    });
    for index in 0..scenario.runs.len() {
        let run = &scenario.runs[index];
        if !run["inline_in_call"].is_null() {
            continue;
        }
        let source = &run["source"];
        set_source(Some(Box::new(FixedSource {
            clock: source["clock"].as_i64().unwrap_or(0),
            seconds: source["seconds"].as_i64().unwrap_or(0),
            random: source["random"].as_i64().unwrap_or(0),
            hex: source["hex"].as_i64().unwrap_or(0),
        })));
        liveness::replace(&py::obj(run.get("live")));
        substrate::settings::set_tuned(py::obj(run.get("tunables")).iter().filter_map(|(k, v)| v.as_f64().map(|f| (k.clone(), f))).collect());
        substrate::inference_window::replace_reservations(&py::obj(run.get("window")));
        match py::obj(run.get("env")).get("MCP_AUTHORITY_KEY") {
            Some(key) => std::env::set_var("MCP_AUTHORITY_KEY", py::str_of(key)),
            None => std::env::remove_var("MCP_AUTHORITY_KEY"),
        }
        let cache = py::obj(run.get("cache"));
        let held = continuity_store::snapshot();
        let seeded = py::obj(run.get("seeded"));
        for (cid, lines) in &cache {
            if held.get(cid) != Some(lines) && !seeded.contains_key(cid) {
                scenario.fail(index, format!("cache: the recorded run found {cid} with {lines} lines in memory, here {:?}", held.get(cid)));
            }
        }
        continuity_store::retain(&cache);
        // a continuity this process holds otherwise than the recorded one (a test built it, or wrote beside the runs): built again from
        // the lines of its journal
        for (cid, lines) in &seeded {
            if held.get(cid) != cache.get(cid) {
                continuity_store::seed(cid, &py::list(Some(lines)));
            }
        }
        execute(&scenario, index);
    }
    set_source(None);
    substrate::settings::set_tuned(HashMap::new());
    std::env::remove_var("MCP_AUTHORITY_KEY");
    Arc::try_unwrap(scenario).ok().map(|s| s.outcome.into_inner().unwrap()).unwrap_or_default()
}

#[test]
fn the_corpus_replays_as_recorded() {
    let corpus = corpus();
    let only = std::env::var("AGENTIC_REPLAY_ONLY").unwrap_or_default();
    let show: usize = std::env::var("AGENTIC_REPLAY_SHOW").ok().and_then(|s| s.parse().ok()).unwrap_or(5);
    let (mut complete, mut passed, mut incomplete, mut concurrent_failed) = (0, 0, 0, 0);
    let mut failed: Vec<(String, Vec<String>)> = Vec::new();
    let mut order = 0;
    for scenario in corpus["scenarios"].as_array().unwrap() {
        let test = scenario["test"].as_str().unwrap_or("");
        if !test.contains(&only) {
            continue;
        }
        let runs = scenario["runs"].as_array().cloned().unwrap_or_default();
        if runs.iter().any(|r| r["outcome"]["error"]["type"] != "CancelledError" && capacities::find(r["capacity"].as_str().unwrap_or("")).is_none()) {
            incomplete += 1; // a run of a capacity this implementation does not have yet
            continue;
        }
        let started = std::time::Instant::now();
        if std::env::var("AGENTIC_REPLAY_TRACE").is_ok() {
            eprintln!("start: {test}");
        }
        let outcome = replay(scenario["runs"].as_array().cloned().unwrap_or_default());
        if started.elapsed().as_secs_f64() > 1.0 {
            eprintln!("slow: {test} {:.1}s", started.elapsed().as_secs_f64());
        }
        order += outcome.order.len();
        if outcome.incomplete {
            incomplete += 1;
            continue;
        }
        complete += 1;
        let real_time = runs.iter().any(|r| REAL_TIME_BOUNDS.iter().any(|b| py::obj(r.get("tunables")).contains_key(*b)));
        if outcome.failures.is_empty() {
            passed += 1;
        } else if scenario["concurrent"] == Value::Bool(true) || real_time {
            eprintln!("apart: {test}");
            concurrent_failed += 1;
        } else {
            failed.push((test.to_string(), outcome.failures));
        }
    }
    for (test, failures) in failed.iter().take(show) {
        eprintln!("FAIL {test}");
        for f in failures.iter().take(3) {
            eprintln!("    {f}");
        }
    }
    eprintln!(
        "replay: {complete} scenarios with every capacity ported, {passed} as recorded, {} differ, {concurrent_failed} concurrent or bounded in real time differ; \
         {incomplete} need capacities not yet ported; {order} differences of key order",
        failed.len()
    );
    assert!(failed.is_empty(), "{} scenarios differ from the corpus", failed.len());
}
