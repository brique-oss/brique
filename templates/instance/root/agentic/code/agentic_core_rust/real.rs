/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The port of the wrapper (substrate/port.py BriquePort): every method is an outbound intention routed by the engine, made through the
//! Rust wrapper runtime. Inside the call it serves, it acts with the call's delegation (and gives the execution slot back while it
//! waits); the work it starts beside the call keeps that delegation (an awaited invocation, as a task inherits it in Python), and the
//! work that outlives the call (a wake and its handler) acts with the wrapper's own authority.

use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use brique_wrapper::{
    json, Address, CallError, CallOptions, Error, Job, Map, MatterClient, Outbound, OutboundParams, Params, Runtime, Timeout, Value,
};

use crate::substrate::errors::{from_engine_error, Fault, Res};
use crate::substrate::ids::CONTEXT;
use crate::substrate::port::{default_timeout_s, wake_attempts, Guard, LinesView, MatterView, OnRefused, Port, SharedPort, StructureView};
use crate::substrate::{authority, py};

/// The error of the runtime as the substrate sees it: an engine error mapped to the most specific class, a timeout, anything else.
pub fn fault(err: Error) -> Fault {
    if let Some(call) = err.downcast_ref::<CallError>() {
        return from_engine_error(&json!({"code": call.code, "message": call.message, "details": call.details}));
    }
    if err.downcast_ref::<Timeout>().is_some() {
        return Fault::other("TimeoutError", "");
    }
    if let Some(transit) = err.downcast_ref::<brique_wrapper::TransitError>() {
        return Fault::other("TransitError", transit.to_string());
    }
    Fault::other("ConnectionError", err.to_string())
}

fn timeout(seconds: Option<f64>) -> Duration {
    Duration::from_secs_f64(seconds.unwrap_or_else(default_timeout_s).max(0.001))
}

/// The revision of a brique section: a decimal text keeps the nanosecond revision exact.
fn revision_of(brique: &Value) -> i64 {
    match brique.get("revision") {
        Some(Value::String(s)) => s.trim().parse().unwrap_or(0),
        Some(v) => v.as_i64().unwrap_or(0),
        None => 0,
    }
}

pub struct RealPort<'a> {
    runtime: Runtime,
    /// the call being served, inside it; None for the work beside it or after it
    params: Option<&'a Params>,
    /// the call's delegation (scoped) or the wrapper's own authority
    outbound: Outbound,
    store: MatterClient,
    from_context: String,
    from_cap: String,
    /// set by own_authority_when_self_called: from then on, nothing goes with the delegation
    own: AtomicBool,
}

impl<'a> RealPort<'a> {
    /// The port of a capacity call: `from_context` is the context of the capacity relative to the wrapper root ("" or "memory").
    pub fn of_call(params: &'a Params, from_context: &str, from_cap: &str) -> RealPort<'a> {
        RealPort {
            runtime: params.runtime().clone(),
            params: Some(params),
            outbound: params.outbound(),
            store: params.store(CONTEXT),
            from_context: from_context.into(),
            from_cap: from_cap.into(),
            own: AtomicBool::new(false),
        }
    }

    /// The port of work of the wrapper itself: its own authority, never a delegation.
    pub fn own_work(runtime: &Runtime, from_context: &str, from_cap: &str) -> RealPort<'static> {
        RealPort {
            runtime: runtime.clone(),
            params: None,
            outbound: runtime.outbound(),
            store: MatterClient::own(runtime, CONTEXT, from_context, from_cap),
            from_context: from_context.into(),
            from_cap: from_cap.into(),
            own: AtomicBool::new(true),
        }
    }

    fn is_own(&self) -> bool {
        self.own.load(Ordering::Relaxed)
    }

    fn matters(&self, context: Option<&str>) -> MatterClient {
        let client = if self.is_own() && self.params.is_some() {
            MatterClient::own(&self.runtime, CONTEXT, &self.from_context, &self.from_cap)
        } else {
            self.store.clone()
        };
        match context {
            Some(c) if c != CONTEXT => client.in_context(c),
            _ => client,
        }
    }

    fn outbound(&self) -> Outbound {
        if self.is_own() {
            self.runtime.outbound()
        } else {
            self.outbound.clone()
        }
    }

    fn emit_and_wait(
        &self,
        reference: &str,
        params: &Value,
        to_type: &str,
        seconds: Option<f64>,
        busy: u32,
    ) -> Result<Map<String, Value>, Error> {
        let (context, cap) = crate::substrate::port::split_capacity_ref(reference).map_err(|f| -> Error { f.text().into() })?;
        // Inside the served call, use its origin and correlation. A background task
        // retains the scoped outbound handle and uses its recorded caller address.
        if let (Some(params_of_call), false, "user") = (self.params, self.is_own(), to_type) {
            let target = Address::new(context.clone(), cap.clone(), to_type);
            let options = CallOptions { timeout: timeout(seconds), busy_attempts: busy };
            return crate::capacity_errors::resolve(&params_of_call.call_with(&target, py::obj(Some(params)), options)?);
        }
        let mut outbound = OutboundParams {
            to_context: context,
            to_cap: cap,
            to_type: to_type.into(),
            from_context: self.from_context.clone(),
            from_cap: self.from_cap.clone(),
            await_response: true,
            timeout: timeout(seconds),
            busy_attempts: busy,
            ..OutboundParams::default()
        };
        if to_type == "user" {
            let result = self.outbound().emit_with_transit(outbound, py::obj(Some(params)))?;
            return crate::capacity_errors::resolve(&result);
        }
        outbound.params = py::obj(Some(params));
        self.outbound().emit_and_wait(outbound)
    }

    fn view(view: brique_wrapper::MatterView) -> MatterView {
        MatterView {
            matter_id: view.id,
            content: Value::Object(view.content),
            descriptor: Value::Object(view.descriptor),
            brique: Value::Object(view.brique),
            revision: view.revision,
        }
    }
}

fn response_of(result: Result<Map<String, Value>, Error>) -> Res<Map<String, Value>> {
    match result {
        Ok(payload) => Ok(py::obj(Some(&json!({"status": "ok", "payload": payload})))),
        Err(err) => match err.downcast_ref::<CallError>() {
            Some(call) => Ok(py::obj(Some(&json!({"status": "error", "error": {"code": call.code, "message": call.message, "details": call.details}})))),
            None => Err(fault(err)),
        },
    }
}

impl Port for RealPort<'_> {
    fn called_by(&self, context: &str, capacity: &str) -> bool {
        self.params.is_some_and(|params| {
            let caller = params.caller();
            caller.context == context && caller.cap == capacity
        })
    }

    fn from_cap(&self) -> String {
        self.from_cap.clone()
    }

    fn for_capacity(&self, cap: &str) -> SharedPort {
        // the work beside the call keeps its authority, as a Python task keeps the delegation it was created with
        Arc::new(RealPort {
            runtime: self.runtime.clone(),
            params: None,
            outbound: self.outbound(),
            store: self.matters(None),
            from_context: self.from_context.clone(),
            from_cap: cap.into(),
            own: AtomicBool::new(self.is_own()),
        })
    }

    fn own(&self) -> SharedPort {
        Arc::new(RealPort::own_work(&self.runtime, &self.from_context, &self.from_cap))
    }

    fn wrapper_name(&self) -> String {
        self.runtime.wrapper_name().to_string()
    }

    fn intention_id(&self) -> Option<String> {
        self.params.map(|p| p.intention_id().to_string()).filter(|i| !i.is_empty())
    }

    fn keepalive(&self) -> Guard {
        match self.params {
            Some(p) => Box::new(p.keepalive()),
            None => Box::new(()),
        }
    }

    fn yielding(&self) -> Guard {
        match self.params {
            Some(p) => Box::new(p.yield_slot()),
            None => Box::new(()),
        }
    }

    fn own_authority_when_self_called(&self) -> bool {
        let Some(params) = self.params else { return false };
        let caller = params.caller();
        if authority::served_for_itself(Some((caller.context.as_str(), caller.cap.as_str()))) {
            self.own.store(true, Ordering::Relaxed);
            return true;
        }
        false
    }

    fn matter_read(&self, matter_id: &str, context: Option<&str>) -> Res<MatterView> {
        self.matters(context).read(matter_id).map(Self::view).map_err(fault)
    }

    fn matter_read_text(&self, context: &str, matter_id: &str) -> Res<String> {
        self.matters(Some(context)).read_text(matter_id).map_err(fault)
    }

    fn matter_read_many(&self, matter_ids: &[String]) -> Res<Vec<MatterView>> {
        let ids: Vec<&str> = matter_ids.iter().map(String::as_str).collect();
        Ok(self.matters(None).read_many(&ids).map_err(fault)?.into_iter().map(Self::view).collect())
    }

    fn matter_stat(&self, matter_id: &str) -> Res<(i64, i64)> {
        self.matters(None).stat(matter_id).map_err(fault)
    }

    fn matter_create_empty(&self, matter_id: &str, descriptor: &Value) -> Res<i64> {
        self.matters(None).create(matter_id, descriptor.clone(), None).map_err(fault)
    }

    fn matter_read_lines(&self, matter_id: &str, offset: i64, length: i64) -> Res<LinesView> {
        let view = self.matters(None).read_lines(matter_id, offset, length).map_err(fault)?;
        Ok(LinesView { lines: view.lines.into_iter().map(Value::Object).collect(), total_lines: view.total_lines, revision: view.revision, offset: view.offset })
    }

    fn matter_append_lines(&self, matter_id: &str, lines: &[Value], expected_line_count: i64) -> Res<i64> {
        let lines: Vec<Map<String, Value>> = lines.iter().map(|l| py::obj(Some(l))).collect();
        self.matters(None).append_lines(matter_id, &lines, expected_line_count).map_err(fault)
    }

    fn matter_objective(&self, matter_id: &str, context: Option<&str>) -> Res<Map<String, Value>> {
        self.matters(context).objective(matter_id).map_err(fault)
    }

    fn matter_exists(&self, matter_id: &str, context: Option<&str>) -> Res<bool> {
        self.matters(context).exists(matter_id).map_err(fault)
    }

    fn matter_create(&self, matter_id: &str, descriptor: &Value, content: &Value) -> Res<i64> {
        self.matters(None).create(matter_id, descriptor.clone(), Some(&py::obj(Some(content)))).map_err(fault)
    }

    fn matter_write(&self, matter_id: &str, content: &Value, expected_revision: Option<i64>) -> Res<i64> {
        self.matters(None).write(matter_id, &py::obj(Some(content)), expected_revision).map_err(fault)
    }

    fn matter_delete(&self, matter_id: &str) -> Res<()> {
        self.matters(None).delete(matter_id).map_err(fault)
    }

    fn structure_read(&self, structure_id: &str) -> Res<StructureView> {
        let payload = self
            .emit_and_wait(&format!("{CONTEXT}/structure.read"), &json!({"structure_id": structure_id}), "matter", None, 0)
            .map_err(fault)?;
        let brique = py::or(payload.get("brique"), json!({}));
        Ok(StructureView {
            structure_id: structure_id.into(),
            functional: py::or(payload.get("functional"), json!({})),
            revision: revision_of(&brique),
            brique,
        })
    }

    fn structure_patch(&self, structure_id: &str, semantic_patch: &Value, expected_revision: i64) -> Res<i64> {
        // the same canonical guard as matter.write; a decimal text keeps the nanosecond revision exact
        let payload = self
            .emit_and_wait(
                &format!("{CONTEXT}/structure.patch"),
                &json!({"structure_id": structure_id, "semantic_patch": semantic_patch, "expected_revision": expected_revision.to_string()}),
                "matter",
                None,
                0,
            )
            .map_err(fault)?;
        Ok(payload.get("revision").and_then(py::int_of).unwrap_or(0))
    }

    fn call_capacity(&self, reference: &str, params: &Value, to_type: &str, timeout_s: Option<f64>) -> Res<Map<String, Value>> {
        self.emit_and_wait(reference, params, to_type, timeout_s, 0).map_err(fault)
    }

    fn call_capacity_response(
        &self,
        reference: &str,
        params: &Value,
        to_type: &str,
        timeout_s: Option<f64>,
        busy_attempts: Option<i64>,
    ) -> Res<Map<String, Value>> {
        let busy = busy_attempts.map(|b| b.max(1) as u32).unwrap_or(0);
        response_of(self.emit_and_wait(reference, params, to_type, timeout_s, busy))
    }

    fn wake(&self, reference: &str, params: &Value, on_refused: Option<OnRefused>) -> Res<()> {
        // The wake is the agentic's own reaction to work waiting in durable state, not a step taken for the caller: it is sent with the
        // wrapper's own authority, beside the capacity on a thread of the wrapper's pool (the run it starts lasts), and a refusal is
        // seen and asked again. When the pool has no thread to give, the wake is refused as by a busy wrapper: nothing was sent.
        let own = RealPort::own_work(&self.runtime, &self.from_context, &self.from_cap);
        let (reference, params) = (reference.to_string(), params.clone());
        let refusal = Arc::new(Mutex::new(on_refused));
        let in_job = refusal.clone();
        let job: Job = Box::new(move || {
            let answer = own.call_capacity_response(&reference, &params, "user", None, Some(wake_attempts()));
            let Some(on_refused) = in_job.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).take() else { return };
            match answer {
                Ok(response) if response.get("status").and_then(Value::as_str) == Some("error") => {
                    on_refused(response.get("error").cloned().unwrap_or(Value::Null))
                }
                Ok(_) => {}
                Err(f) => {
                    let reason = if f.class == "TimeoutError" { "timeout" } else { "transport_error" };
                    let error = if f.is_agentic() {
                        let mut details = f.details.clone();
                        details.entry("reason").or_insert(json!(f.reason));
                        details.insert("outcome".into(), json!("unknown"));
                        json!({"code": f.code(), "message": f.message, "details": details})
                    } else {
                        let message = if f.message.is_empty() { reason.to_string() } else { f.message.clone() };
                        json!({"code": "unavailable", "message": message, "details": {"reason": reason, "outcome": "unknown"}})
                    };
                    on_refused(error);
                }
            }
        });
        if spawn_beside(&self.runtime, job).is_err() {
            if let Some(on_refused) = refusal.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).take() {
                on_refused(json!({
                    "code": "refused",
                    "message": "agentic_core has no thread left for the wake",
                    "details": {"reason": "busy", "outcome": "not_run"},
                }));
            }
        }
        Ok(())
    }

    fn spawn(&self, job: Box<dyn FnOnce() + Send>) {
        // An awaited invocation runs beside the capacity on a thread of the wrapper's pool. When the pool has no thread to give,
        // it runs here: the loop waits for it, but its Response is never lost.
        if let Err(job) = spawn_beside(&self.runtime, job) {
            let role = crate::substrate::inference_window::keep_role();
            job();
            crate::substrate::inference_window::leave_loop(role);
        }
    }

    fn fire_and_forget(&self, reference: &str, params: &Value, to_type: &str) -> Res<()> {
        let (context, cap) = crate::substrate::port::split_capacity_ref(reference)?;
        let mut outbound = OutboundParams {
            to_context: context,
            to_cap: cap,
            to_type: to_type.into(),
            from_context: self.from_context.clone(),
            from_cap: self.from_cap.clone(),
            await_response: false,
            ..OutboundParams::default()
        };
        if to_type == "user" {
            return self.outbound().emit_with_transit(outbound, py::obj(Some(params))).map(|_| ()).map_err(fault);
        }
        outbound.params = py::obj(Some(params));
        self.outbound().emit_intention(outbound).map_err(fault)
    }

    fn file_read(&self, path: &str) -> Res<String> {
        std::fs::read_to_string(path).map_err(|e| {
            let class = if e.kind() == std::io::ErrorKind::NotFound { "FileNotFoundError" } else { "OSError" };
            Fault::other(class, e.to_string())
        })
    }

    fn file_write(&self, path: &str, value: &Value) -> Res<()> {
        let text = py::dumps(value, py::Dumps { sort_keys: false, ensure_ascii: false, compact: false });
        brique_wrapper::write_atomic(path, text.as_bytes()).map_err(|error| Fault::other("OSError", error.to_string()))
    }
}

/// Runs `job` beside the capacity on a thread of the wrapper's pool (Wrapper.md §14: threads follow the work that runs), not on a
/// thread of its own. Gives the job back when the pool has no thread to give. Outside a started runtime (a test), a plain thread.
fn spawn_beside(runtime: &Runtime, job: Job) -> Result<(), Job> {
    // a thread of the pool runs one job after another: no role of an earlier work stays on it
    let job: Job = Box::new(move || {
        crate::substrate::inference_window::forget_role();
        job()
    });
    match runtime.scheduler() {
        Some(scheduler) => scheduler.spawn(job),
        None => {
            std::thread::spawn(job);
            Ok(())
        }
    }
}
