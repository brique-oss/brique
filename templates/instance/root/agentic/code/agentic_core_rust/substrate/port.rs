/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! What a capacity asks of the engine (substrate/port.py BriquePort): the Matter operations, the Structure of the continuities, the
//! calls to capacities and the wakes. The capacities see only this trait: the wrapper serves it with outbound intentions (`real.rs`),
//! the conformance replay with the answers the Python implementation recorded.

use std::any::Any;
use std::sync::Arc;

use brique_wrapper::{Map, Value};

use super::errors::{agentic, Res};

/// A Matter as read: its substance (`content`), the functional section of its descriptor, its brique section and its revision.
#[derive(Clone, Debug, PartialEq)]
pub struct MatterView {
    pub matter_id: String,
    pub content: Value,
    pub descriptor: Value,
    pub brique: Value,
    pub revision: i64,
}

/// A range of lines of a line-framed (JSON Lines) Matter, each line parsed, with the committed dimensions.
#[derive(Clone, Debug, PartialEq)]
pub struct LinesView {
    pub lines: Vec<Value>,
    pub total_lines: i64,
    pub revision: i64,
    pub offset: i64,
}

#[derive(Clone, Debug, PartialEq)]
pub struct StructureView {
    pub structure_id: String,
    pub functional: Value,
    pub brique: Value,
    pub revision: i64,
}

/// What a guard holds while it lives (a keepalive, a slot given back): dropping it ends it.
pub type Guard = Box<dyn Any>;

/// Told when a wake stays refused, or fails with an unknown outcome: the error object of the answer.
pub type OnRefused = Box<dyn FnOnce(Value) + Send>;

pub type SharedPort = Arc<dyn Port>;

pub trait Port: Send + Sync {
    /// The capacity being served.
    fn from_cap(&self) -> String;
    /// The same access for another capacity of this wrapper (BriquePort(runtime, cap)).
    fn for_capacity(&self, cap: &str) -> SharedPort;
    /// The same access with the wrapper's own authority, for work that outlives the call (the handler of a wake): never the delegation
    /// of the call being served, which the engine revokes when the call is answered.
    fn own(&self) -> SharedPort {
        self.for_capacity(&self.from_cap())
    }
    /// The wrapper this port belongs to: the owner written in the run_id of a run it starts ("" when unknown).
    fn wrapper_name(&self) -> String {
        String::new()
    }
    /// The identifier of the intention this capacity serves: what makes a derived identifier replayable.
    fn intention_id(&self) -> Option<String>;
    /// Acknowledge the capacity as long-running, with a heartbeat, until the guard is dropped.
    fn keepalive(&self) -> Guard;
    /// Give the execution slot back while this work waits for something that is not an answer of the engine.
    fn yielding(&self) -> Guard;

    fn matter_read(&self, matter_id: &str, context: Option<&str>) -> Res<MatterView>;
    fn matter_read_text(&self, context: &str, matter_id: &str) -> Res<String>;
    fn matter_read_many(&self, matter_ids: &[String]) -> Res<Vec<MatterView>>;
    /// (revision, total_lines) of a line-framed Matter.
    fn matter_stat(&self, matter_id: &str) -> Res<(i64, i64)>;
    fn matter_create_empty(&self, matter_id: &str, descriptor: &Value) -> Res<i64>;
    fn matter_read_lines(&self, matter_id: &str, offset: i64, length: i64) -> Res<LinesView>;
    fn matter_append_lines(&self, matter_id: &str, lines: &[Value], expected_line_count: i64) -> Res<i64>;
    fn matter_objective(&self, matter_id: &str, context: Option<&str>) -> Res<Map<String, Value>>;
    fn matter_exists(&self, matter_id: &str, context: Option<&str>) -> Res<bool>;
    fn matter_create(&self, matter_id: &str, descriptor: &Value, content: &Value) -> Res<i64>;
    fn matter_write(&self, matter_id: &str, content: &Value, expected_revision: Option<i64>) -> Res<i64>;
    fn matter_delete(&self, matter_id: &str) -> Res<()>;

    fn structure_read(&self, structure_id: &str) -> Res<StructureView>;
    fn structure_patch(&self, structure_id: &str, semantic_patch: &Value, expected_revision: i64) -> Res<i64>;

    /// Invoke a capacity and wait for its final payload; an error answer is an error.
    fn call_capacity(&self, reference: &str, params: &Value, to_type: &str, timeout_s: Option<f64>) -> Res<Map<String, Value>>;
    /// The whole answer {status, payload | error}. A callee that refuses because it is busy is asked again, `busy_attempts` in all.
    fn call_capacity_response(
        &self,
        reference: &str,
        params: &Value,
        to_type: &str,
        timeout_s: Option<f64>,
        busy_attempts: Option<i64>,
    ) -> Res<Map<String, Value>>;
    /// Start a capacity without waiting for it to end, and without losing the request (see port.py).
    fn wake(&self, reference: &str, params: &Value, on_refused: Option<OnRefused>) -> Res<()>;
    /// Non-blocking invoke: no answer is awaited.
    fn fire_and_forget(&self, reference: &str, params: &Value, to_type: &str) -> Res<()>;

    /// The text of a substance file of a memory (FileNotFoundError when it is missing).
    fn file_read(&self, path: &str) -> Res<String>;
    /// Replace a substance file of a memory at once: a reader sees the previous content or the new one, never a part.
    fn file_write(&self, path: &str, value: &Value) -> Res<()>;

    /// A request agentic_core sent to itself (pilot.activate started by mailbox.send...) drops the delegation it was served with: the
    /// work it starts acts with agentic_core's own authority (substrate/authority.rs). Returns whether it did.
    fn own_authority_when_self_called(&self) -> bool {
        false
    }

    /// Run `job` beside the capacity (a thread of its own): an awaited invocation of pilot.activate. `first` is the first call the job
    /// makes (method, arguments), for the replay of the corpus, which runs the job where the recorded run made that call.
    fn spawn(&self, first: (&str, Value), job: Box<dyn FnOnce() + Send>) {
        let _ = first;
        std::thread::spawn(job);
    }

    /// call_capacity of a user capacity, with the default timeout.
    fn call(&self, reference: &str, params: &Value) -> Res<Map<String, Value>> {
        self.call_capacity(reference, params, "user", None)
    }
}

/// '/root/llm/infer' -> ('/root/llm', 'infer').
pub fn split_capacity_ref(reference: &str) -> Res<(String, String)> {
    let text = reference.trim();
    // '@ext_peer:/root/x/cap': a capacity of another instance
    let local = if text.starts_with("@ext_") && text.contains(":/") { text.split_once(':').map(|(_, l)| l).unwrap_or(text) } else { text };
    if !local.starts_with('/') || local.matches('/').count() < 2 {
        return Err(agentic(format!("capacity reference must be absolute: {}", super::py::repr_str(reference)), Map::new()));
    }
    let (context, cap) = text.rsplit_once('/').unwrap_or((text, ""));
    Ok((context.to_string(), cap.to_string()))
}

/// The attempts of a wake refused "busy": of the order of 35 s, a waiting request costs one thread.
pub fn wake_attempts() -> i64 {
    static ATTEMPTS: std::sync::OnceLock<i64> = std::sync::OnceLock::new();
    super::settings::tuned_int("port.WAKE_ATTEMPTS", *ATTEMPTS.get_or_init(|| {
        super::settings::int("WAKE_ATTEMPTS", 40, 1, "attempts in all of a wake refused \"busy\": of the order of 35 s, a waiting request costs one task")
    }))
}

/// The inactivity budget of a call (renewed by every `running` of the callee).
pub fn default_timeout_s() -> f64 {
    static TIMEOUT: std::sync::OnceLock<f64> = std::sync::OnceLock::new();
    *TIMEOUT.get_or_init(|| {
        super::settings::float("DEFAULT_TIMEOUT_S", 60.0, 1.0, "inactivity budget of a call (renewed by every `running` of the callee)")
    })
}
