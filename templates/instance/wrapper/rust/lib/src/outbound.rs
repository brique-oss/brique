/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The API hosted code uses to emit intentions (Wrapper.md §12, §13). An API scoped to a capacity call keeps the opaque
//! delegation of that call, forces the correlation of its children and gives the execution slot back while it waits.

use std::sync::Arc;
use std::time::Duration;

use serde_json::{json, Map, Value};

use crate::busy::{busy_attempts, random_pause};
use crate::correlator::await_final;
use crate::scheduler::Lease;
use crate::transit::{is_transit_ref, matter_entries, CallScope, TransitValue};
use crate::{
    Address, Arg, Args, CallError, Correlation, Envelope, Error, Intention, Params, Response, Runtime, Timeout, YieldGuard,
    KIND_INTENTION, STATUS_OK, TYPE_EXECUTION,
};

/// Notified for each intermediate `running` acknowledgement: its count from one, and the time since the intention was sent.
pub type RunningFn = Arc<dyn Fn(u32, Duration) + Send + Sync>;

/// An outbound intention emitted by hosted code.
#[derive(Clone)]
pub struct OutboundParams {
    pub to_context: String,
    pub to_cap: String,
    pub to_type: String,
    /// The calling capacity's own context, relative to the wrapper root (Wrapper.md §11.1).
    pub from_context: String,
    /// The calling capacity's own exact name.
    pub from_cap: String,
    /// `execution` when empty.
    pub from_type: String,
    pub params: Map<String, Value>,
    pub matters: Vec<Value>,
    pub await_response: bool,
    /// Ignored in a delegated call, whose correlation is forced from the call it serves.
    pub correlation: Correlation,
    pub on_running: Option<RunningFn>,
    /// Attempts in all for a call refused because its callee is busy; 0 for `BRIQUE_BUSY_ATTEMPTS`.
    pub busy_attempts: u32,
    /// The inactivity budget of the wait: each `running` received renews it.
    pub timeout: Duration,
}

impl Default for OutboundParams {
    fn default() -> Self {
        OutboundParams {
            to_context: String::new(),
            to_cap: String::new(),
            to_type: String::new(),
            from_context: String::new(),
            from_cap: String::new(),
            from_type: String::new(),
            params: Map::new(),
            matters: Vec::new(),
            await_response: false,
            correlation: Correlation::default(),
            on_running: None,
            busy_attempts: 0,
            timeout: crate::duration::call_silence(),
        }
    }
}

/// The outbound API, scoped to a capacity call or not.
#[derive(Clone)]
pub struct Outbound {
    runtime: Runtime,
    origin: Option<Arc<Intention>>,
    delegation: String,
    lease: Option<Arc<Lease>>,
}

impl Outbound {
    pub(crate) fn unscoped(runtime: Runtime) -> Outbound {
        Outbound { runtime, origin: None, delegation: String::new(), lease: None }
    }

    pub(crate) fn scoped(runtime: Runtime, origin: Arc<Intention>, delegation: String, lease: Option<Arc<Lease>>) -> Outbound {
        Outbound { runtime, origin: Some(origin), delegation, lease }
    }

    fn yield_slot(&self) -> YieldGuard {
        match &self.lease {
            Some(lease) => lease.yield_slot(),
            None => YieldGuard::none(),
        }
    }

    fn wrapper_identity(&self) -> Map<String, Value> {
        let mut identity = Map::new();
        identity.insert("id".into(), json!(self.runtime.wrapper_name()));
        identity.insert("kind".into(), json!("wrapper"));
        identity
    }

    /// The identity and correlation of a child of a delegated call: an empty identity (the engine stamps it) and the root and
    /// parent of the call being served.
    fn delegated_fields(&self) -> Result<(Map<String, Value>, Correlation), Error> {
        let origin = self.origin.as_ref().filter(|origin| !origin.intention_id.is_empty());
        let Some(origin) = origin else {
            return Err("delegated outbound intention has no valid parent".into());
        };
        let root = if origin.correlation.root_intention_id.is_empty() {
            origin.intention_id.clone()
        } else {
            origin.correlation.root_intention_id.clone()
        };
        Ok((Map::new(), Correlation { root_intention_id: root, parent_intention_id: origin.intention_id.clone() }))
    }

    /// Sends an outbound intention; when `await_response` is set it also waits for the final response.
    pub fn emit_intention(&self, params: OutboundParams) -> Result<(), Error> {
        self.emit(params).map(|_| ())
    }

    /// Sends an outbound intention and returns the payload of its final response. An error response is a [`CallError`]; a call
    /// refused busy is asked again (`BRIQUE_BUSY_ATTEMPTS` in all, or `busy_attempts`); silence beyond the budget is a [`Timeout`].
    pub fn emit_and_wait(&self, mut params: OutboundParams) -> Result<Map<String, Value>, Error> {
        params.await_response = true;
        self.emit(params)
    }

    /// Sends typed arguments using the runtime's transit carriers. The outbound handle retains its delegation and wait
    /// semantics. One-way sends use expiring carriers for large values because a silent rejection cannot release an object.
    pub fn emit_with_transit(&self, mut params: OutboundParams, args: impl Into<Args>) -> Result<Params, Error> {
        let target = Address::new(&params.to_context, &params.to_cap, &params.to_type);
        let origin = self.origin.clone().unwrap_or_else(|| {
            Arc::new(Intention {
                to: Address::new(&params.from_context, &params.from_cap, TYPE_EXECUTION),
                ..Intention::default()
            })
        });
        let scope = CallScope { intention: Some(origin.clone()), delegation: self.delegation.clone(), lease: self.lease.clone() };
        let transit = self.runtime.transit()?;
        let mut posted = Vec::new();
        let mut matters = std::mem::take(&mut params.matters);
        let release = |posted: &[Value]| transit.release_all(&self.runtime, posted, &scope);
        for (name, arg) in args.into().0 {
            let value = match arg {
                Arg::Matter(reference) => {
                    matters.extend(matter_entries(&name, std::slice::from_ref(&reference)).inspect_err(|_| release(&posted))?);
                    continue;
                }
                Arg::Matters(references) => {
                    matters.extend(matter_entries(&name, &references).inspect_err(|_| release(&posted))?);
                    continue;
                }
                Arg::Value(value) => TransitValue::Json(value),
                Arg::Bytes(bytes) => TransitValue::Bytes(bytes),
            };
            let given_ref = matches!(&value, TransitValue::Json(json) if is_transit_ref(json));
            let out = transit
                .emit_for_delivery(&self.runtime, value, &target, &scope, params.await_response)
                .inspect_err(|_| release(&posted))?;
            if !given_ref && is_transit_ref(&out) {
                posted.push(out.clone());
            } else if let Value::Array(items) = &out {
                posted.extend(items.iter().filter(|item| is_transit_ref(item)).cloned());
            }
            params.params.insert(name, out);
        }
        params.matters = matters;
        match self.emit(params) {
            Ok(payload) => Ok(Params::new(payload, self.runtime.clone(), origin, self.delegation.clone(), self.lease.clone())),
            Err(err) => {
                // A timed-out receiver may still consume the values.
                if err.downcast_ref::<Timeout>().is_none() {
                    release(&posted);
                }
                Err(err)
            }
        }
    }

    fn emit(&self, params: OutboundParams) -> Result<Map<String, Value>, Error> {
        if !params.await_response {
            return self.emit_once(&params);
        }
        let attempts = if params.busy_attempts > 0 { params.busy_attempts } else { busy_attempts() };
        let mut attempt = 0;
        loop {
            let result = self.emit_once(&params);
            match &result {
                Err(err) if attempt + 1 < attempts && crate::is_busy(err.as_ref()) => {
                    let _resume = self.yield_slot(); // the pause does not hold an execution slot
                    std::thread::sleep(random_pause(attempt));
                }
                _ => return result,
            }
            attempt += 1;
        }
    }

    fn emit_once(&self, params: &OutboundParams) -> Result<Map<String, Value>, Error> {
        let id = crate::ids::new_id();
        let (identity, correlation) = if self.delegation.is_empty() {
            (self.wrapper_identity(), params.correlation.clone())
        } else {
            self.delegated_fields()?
        };
        let from_type = if params.from_type.is_empty() { TYPE_EXECUTION } else { &params.from_type };
        let envelope = Envelope::intention(Intention {
            intention_id: id.clone(),
            await_response: params.await_response,
            to: Address::new(params.to_context.clone(), params.to_cap.clone(), params.to_type.clone()),
            from: Address::new(params.from_context.clone(), params.from_cap.clone(), from_type),
            identity,
            params: params.params.clone(),
            matters: params.matters.clone(),
            correlation,
        });
        self.send_and_wait(&id, &envelope, KIND_INTENTION, params.await_response, params.timeout, params.on_running.as_ref())
            .map(Option::unwrap_or_default)
    }

    /// Sends a complete Brique intention (the inner object) and, when its `await_response` is true, returns the payload of its
    /// final response. A refusal busy is asked again like `emit_and_wait`: the first attempt keeps the `intention_id` given,
    /// each new one has an id of its own since the refused one is spent.
    pub fn send_raw_intention(
        &self,
        intention: Map<String, Value>,
        on_running: Option<RunningFn>,
    ) -> Result<Option<Map<String, Value>>, Error> {
        let awaiting = intention.get("await_response").and_then(Value::as_bool).unwrap_or(false);
        if !awaiting {
            return self.send_raw_once(intention, on_running.as_ref());
        }
        let attempts = busy_attempts();
        let mut attempt = 0;
        loop {
            let mut next = intention.clone();
            if attempt > 0 {
                next.remove("intention_id");
            }
            let result = self.send_raw_once(next, on_running.as_ref());
            match &result {
                Err(err) if attempt + 1 < attempts && crate::is_busy(err.as_ref()) => {
                    let _resume = self.yield_slot();
                    std::thread::sleep(random_pause(attempt));
                }
                _ => return result,
            }
            attempt += 1;
        }
    }

    fn send_raw_once(
        &self,
        mut intention: Map<String, Value>,
        on_running: Option<&RunningFn>,
    ) -> Result<Option<Map<String, Value>>, Error> {
        let id = match intention.get("intention_id").and_then(Value::as_str).filter(|id| !id.is_empty()) {
            Some(id) => id.to_string(),
            None => {
                let id = crate::ids::new_id();
                intention.insert("intention_id".into(), json!(id));
                id
            }
        };
        let awaiting = intention.get("await_response").and_then(Value::as_bool).unwrap_or(false);
        if !self.delegation.is_empty() {
            let (identity, correlation) = self.delegated_fields()?;
            intention.insert("identity".into(), Value::Object(identity));
            intention.insert("correlation".into(), serde_json::to_value(correlation)?);
        }
        let envelope = json!({ "kind": KIND_INTENTION, "ts": crate::ids::utc_now(), "intention": intention });
        self.send_and_wait(&id, &envelope, KIND_INTENTION, awaiting, crate::duration::call_silence(), on_running)
    }

    fn send_and_wait<T: serde::Serialize>(
        &self,
        id: &str,
        envelope: &T,
        kind: &str,
        awaiting: bool,
        timeout: Duration,
        on_running: Option<&RunningFn>,
    ) -> Result<Option<Map<String, Value>>, Error> {
        let shared = &self.runtime.shared;
        if awaiting {
            if let Some(reason) = shared.correlator.closed() {
                return response_payload(crate::correlator::cancelled(id.to_string(), reason)).map(Some);
            }
        }
        let receiver = if awaiting { Some(shared.correlator.register(id)?) } else { None };
        if let Err(err) = shared.transport.send_message(envelope, kind, &self.delegation) {
            shared.correlator.unregister(id);
            return Err(format!("outbound send: {err}").into());
        }
        let Some(receiver) = receiver else {
            return Ok(None);
        };
        let response = {
            let _resume = self.yield_slot();
            await_final(&receiver, Some(timeout), on_running.map(|callback| callback.as_ref()))
        };
        shared.correlator.unregister(id);
        match response {
            Some(response) => response_payload(response).map(Some),
            None => Err(Box::new(Timeout { intention_id: id.to_string() })),
        }
    }
}

pub(crate) fn response_payload(response: Response) -> Result<Map<String, Value>, Error> {
    if response.status == STATUS_OK {
        return Ok(response.payload);
    }
    let mut failure = match &response.error {
        Some(error) => CallError::from_value(&json!({ "code": error.code, "message": error.message, "details": error.details })),
        None => CallError::from_value(&Value::Null),
    };
    if response.error.as_ref().map_or(true, |error| error.message.is_empty()) {
        failure.message = "outbound intention failed".into();
    }
    Err(Box::new(failure))
}
