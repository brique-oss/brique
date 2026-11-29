/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! What a capacity handler receives: the parameters of the call and the means to act within it.

use std::collections::{HashMap, HashSet};
use std::sync::{Arc, Mutex};

use serde_json::{Map, Value};

use crate::scheduler::Lease;
use crate::transit::{is_transit_ref, matter_entries, CallScope, TransitError, TransitValue};
use crate::{
    Address, Arg, Args, CriticalSection, Error, Intention, Keepalive, MatterRef, Outbound, OutboundParams, Runtime, YieldGuard,
};

/// The options of [`Params::call_with`].
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct CallOptions {
    /// The inactivity budget of the wait: each `running` received renews it.
    pub timeout: std::time::Duration,
    /// Attempts in all when the callee is busy; 0 for `BRIQUE_BUSY_ATTEMPTS`.
    pub busy_attempts: u32,
}

impl Default for CallOptions {
    fn default() -> Self {
        CallOptions { timeout: std::time::Duration::from_secs(30), busy_attempts: 0 }
    }
}

/// The parameters of a capacity call, or the payload of the result of a call it made. Incoming Matters are under `@matter`, by
/// name (Wrapper.md §10.1). A transit reference is resolved when hosted code asks for its value, once; the references nobody
/// consumed are released when the parameters are dropped.
pub struct Params {
    values: Map<String, Value>,
    runtime: Runtime,
    origin: Arc<Intention>,
    delegation: String,
    lease: Option<Arc<Lease>>,
    resolved: Mutex<HashMap<String, TransitValue>>,
    consumed: Mutex<HashSet<String>>,
}

impl Params {
    pub(crate) fn new(
        values: Map<String, Value>,
        runtime: Runtime,
        origin: Arc<Intention>,
        delegation: String,
        lease: Option<Arc<Lease>>,
    ) -> Params {
        Params {
            values,
            runtime,
            origin,
            delegation,
            lease,
            resolved: Mutex::new(HashMap::new()),
            consumed: Mutex::new(HashSet::new()),
        }
    }

    fn scope(&self) -> CallScope {
        CallScope { intention: Some(self.origin.clone()), delegation: self.delegation.clone(), lease: self.lease.clone() }
    }

    /// The parameters as they arrived, transit references unresolved.
    pub fn raw(&self) -> &Map<String, Value> {
        &self.values
    }

    /// The parameter as it arrived, unresolved.
    pub fn get(&self, key: &str) -> Option<&Value> {
        self.values.get(key)
    }

    /// The parameter as a string, resolved; "" when it is absent or not a string.
    pub fn string(&self, key: &str) -> String {
        match self.values.get(key) {
            Some(Value::String(text)) => text.clone(),
            Some(raw) if is_transit_ref(raw) => {
                self.value(key).ok().and_then(|value| value.as_str().map(str::to_string)).unwrap_or_default()
            }
            _ => String::new(),
        }
    }

    /// The parameter as a number; 0 when it is absent or not a number.
    pub fn float(&self, key: &str) -> f64 {
        self.values.get(key).and_then(Value::as_f64).unwrap_or(0.0)
    }

    /// The parameter as an integer, exact up to 64 bits; `None` when it is absent or not an integer.
    pub fn int(&self, key: &str) -> Option<i64> {
        self.values.get(key).and_then(Value::as_i64)
    }

    /// The parameter as a boolean; false when it is absent or not a boolean.
    pub fn bool(&self, key: &str) -> bool {
        self.values.get(key).and_then(Value::as_bool).unwrap_or(false)
    }

    fn resolve_key(&self, key: &str) -> Result<TransitValue, Error> {
        if let Some(value) = self.resolved.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).get(key) {
            return Ok(value.clone());
        }
        let value = match self.values.get(key) {
            Some(raw) => self.resolve_param(raw)?,
            None => match self.incoming(key) {
                Some(entry) => {
                    let references = incoming_refs(key, entry)?;
                    TransitValue::Json(if entry.is_array() {
                        Value::Array(references.iter().map(MatterRef::to_value).collect())
                    } else {
                        references[0].to_value()
                    })
                }
                None => return Err(Box::new(TransitError::new("not_found", format!("missing parameter '{key}'")))),
            },
        };
        self.resolved.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).insert(key.into(), value.clone());
        self.consumed.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).insert(key.into());
        Ok(value)
    }

    /// A list is walked, one level: each element that is a reference is resolved as a parameter would be; a list without
    /// reference is returned as it is.
    fn resolve_param(&self, raw: &Value) -> Result<TransitValue, Error> {
        let transit = self.runtime.transit()?;
        match raw {
            Value::Array(items) if items.iter().any(is_transit_ref) => {
                let mut out = Vec::with_capacity(items.len());
                for item in items {
                    match transit.resolve(&self.runtime, item, &self.scope())? {
                        TransitValue::Json(value) => out.push(value),
                        TransitValue::Bytes(_) => {
                            return Err(Box::new(TransitError::new(
                                "type_mismatch",
                                "a list element is binary: no JSON value holds it",
                            )))
                        }
                    }
                }
                Ok(TransitValue::Json(Value::Array(out)))
            }
            Value::Array(_) => Ok(TransitValue::Json(raw.clone())),
            _ => transit.resolve(&self.runtime, raw, &self.scope()),
        }
    }

    /// The value of a parameter, resolved: inline, wrapper-local `@object`, shared-filesystem `@file` or transient `@matter`,
    /// consumed once and memoized. For an incoming semantic Matter it is the wire form of its reference (a list when several
    /// Matters are bound under the name), never its content. A binary value is read with [`Params::bytes`].
    pub fn value(&self, key: &str) -> Result<Value, Error> {
        match self.resolve_key(key)? {
            TransitValue::Json(value) => Ok(value),
            TransitValue::Bytes(_) => {
                Err(Box::new(TransitError::new("type_mismatch", format!("parameter '{key}' is binary: read it with bytes()"))))
            }
        }
    }

    /// The bytes of a parameter, resolved: a binary value, or the UTF-8 of a text.
    pub fn bytes(&self, key: &str) -> Result<Vec<u8>, Error> {
        match self.resolve_key(key)? {
            TransitValue::Bytes(bytes) => Ok(bytes),
            TransitValue::Json(Value::String(text)) => Ok(text.into_bytes()),
            TransitValue::Json(_) => {
                Err(Box::new(TransitError::new("type_mismatch", format!("parameter '{key}' is neither binary nor text"))))
            }
        }
    }

    fn incoming(&self, key: &str) -> Option<&Value> {
        self.values.get("@matter").and_then(Value::as_object).and_then(|matters| matters.get(key))
    }

    /// The ordered Matters bound under one name, never read. A name bound to one Matter gives a list of one; a name with none
    /// is a `not_found` [`TransitError`].
    pub fn matters(&self, key: &str) -> Result<Vec<MatterRef>, Error> {
        match self.incoming(key) {
            Some(entry) => incoming_refs(key, entry),
            None => Err(Box::new(TransitError::new("not_found", format!("missing matter parameter '{key}'")))),
        }
    }

    /// A parameter, or a field of a call result, as a [`MatterRef`], never read: an incoming semantic Matter, or a field that
    /// holds exactly the wire form `{"context","id"[,"mode"]}`. `not_found` when the name is absent, `type_mismatch` when the
    /// field is not a Matter reference or holds several Matters (read them with [`Params::matters`]).
    pub fn matter(&self, key: &str) -> Result<MatterRef, Error> {
        if let Some(entry) = self.incoming(key) {
            if let Value::Array(list) = entry {
                return Err(Box::new(TransitError::new(
                    "type_mismatch",
                    format!("matter parameter '{key}' holds {} Matters: read it with matters()", list.len()),
                )));
            }
            return incoming_refs(key, entry).map(|mut references| references.remove(0));
        }
        let raw = self.values.get(key).filter(|_| key != "@matter");
        let Some(raw) = raw else {
            return Err(Box::new(TransitError::new("not_found", format!("missing parameter '{key}'"))));
        };
        MatterRef::exact(raw).ok_or_else(|| {
            Box::new(TransitError::new(
                "type_mismatch",
                format!("parameter '{key}' is not a Matter reference (expected context, id and optional mode)"),
            )) as Error
        })
    }

    /// The transport representation of `value` for `target`, as `call` would send it: for hosted code that prepares a value
    /// before it issues the call.
    pub fn emit(&self, value: impl Into<crate::TransitValue>, target: &Address) -> Result<Value, Error> {
        self.runtime.transit()?.emit(&self.runtime, value.into(), target, &self.scope())
    }

    /// Calls `target` through the engine as a child of this call: each value argument takes the form its destination calls
    /// for, each Matter argument goes to `intention.matters` under its name. When the call fails (the callee is not found or
    /// answers an error), what was posted is released; after a timeout it is not, since the callee may still take it. The result is a `Params`
    /// whose unconsumed references are released when it is dropped.
    pub fn call(&self, target: &Address, args: impl Into<Args>) -> Result<Params, Error> {
        self.call_with(target, args, CallOptions::default())
    }

    /// `call` with its own inactivity budget and number of attempts when the callee is busy.
    pub fn call_with(&self, target: &Address, args: impl Into<Args>, options: CallOptions) -> Result<Params, Error> {
        let transit = self.runtime.transit()?;
        let scope = self.scope();
        let mut emitted = Map::new();
        let mut posted = Vec::new();
        let mut matters = Vec::new();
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
            let out = transit.emit(&self.runtime, value, target, &scope).inspect_err(|_| release(&posted))?;
            if !given_ref && is_transit_ref(&out) {
                posted.push(out.clone());
            } else if let Value::Array(items) = &out {
                posted.extend(items.iter().filter(|item| is_transit_ref(item)).cloned());
            }
            emitted.insert(name, out);
        }
        let (from, correlation) = scope.origin(&self.runtime);
        let answer = self.outbound().emit_and_wait(OutboundParams {
            to_context: target.context.clone(),
            to_cap: target.cap.clone(),
            to_type: target.r#type.clone(),
            from_context: from.context,
            from_cap: from.cap,
            params: emitted,
            matters,
            correlation,
            timeout: options.timeout,
            busy_attempts: options.busy_attempts,
            ..OutboundParams::default()
        });
        match answer {
            Ok(payload) => {
                Ok(Params::new(payload, self.runtime.clone(), self.origin.clone(), self.delegation.clone(), self.lease.clone()))
            }
            Err(err) => {
                // not found, refused, failed, or not even sent: released; after a timeout the callee may still take it
                if err.downcast_ref::<crate::Timeout>().is_none() {
                    release(&posted);
                }
                Err(err)
            }
        }
    }

    /// The client of the Matters of `context` ("" for the context of the capacity being served): its calls are children of
    /// this call (Wrapper.md §14.1.5).
    pub fn store(&self, context: &str) -> crate::MatterClient {
        let scope = self.scope();
        let context = if context.is_empty() { scope.origin(&self.runtime).0.context } else { context.to_string() };
        crate::MatterClient::new(self.runtime.clone(), scope, context)
    }

    /// The runtime of the wrapper.
    pub fn runtime(&self) -> &Runtime {
        &self.runtime
    }

    /// The outbound API scoped to this exact engine-delivered call: child intentions inherit its opaque delegation, have their
    /// correlation forced from it, and give its execution slot back while they wait. Hosted code never handles the delegation.
    pub fn outbound(&self) -> Outbound {
        Outbound::scoped(self.runtime.clone(), self.origin.clone(), self.delegation.clone(), self.lease.clone())
    }

    /// The origin address of the intention being served, as the engine delivered it: for a restricted wrapper the engine pins
    /// its context to that wrapper's boundary, and a step of a DSL plan carries the address of the plan.
    pub fn caller(&self) -> &Address {
        &self.origin.from
    }

    /// The identifier of the intention being served.
    pub fn intention_id(&self) -> &str {
        &self.origin.intention_id
    }

    /// True once the wrapper stopped receiving: a handler that waits on long external work stops early.
    pub fn is_cancelled(&self) -> bool {
        self.runtime.is_cancelled()
    }

    /// Gives the execution slot of this call back while it waits for something that is not an engine answer (an admission
    /// queue, a lock of its own); dropping the guard takes it back. The runtime already does it for outbound calls.
    pub fn yield_slot(&self) -> YieldGuard {
        match &self.lease {
            Some(lease) => lease.yield_slot(),
            None => YieldGuard::none(),
        }
    }

    /// Holds the lock of every key until the section is dropped (Wrapper.md §14.1.4). The keys are taken in sorted order, and a
    /// wait for a taken lock gives this call's execution slot back.
    pub fn critical(&self, keys: &[&str]) -> CriticalSection {
        let scheduler = self.runtime.scheduler().expect("a capacity call runs inside a started runtime");
        scheduler.critical(self.lease.as_ref(), keys)
    }

    /// Sends one `running` response for this call: its caller keeps waiting and renews its inactivity budget.
    pub fn notify_running(&self) -> Result<(), Error> {
        crate::router::send_running(&self.runtime, &self.origin, &self.delegation)
    }

    /// A `running` at once, then one every `BRIQUE_HEARTBEAT_MS`, until the returned guard is dropped. The heartbeat is never
    /// automatic: ask for it where the work may last, never around code that could be stuck.
    pub fn keepalive(&self) -> Keepalive {
        let (runtime, origin, delegation) = (self.runtime.clone(), self.origin.clone(), self.delegation.clone());
        crate::running::keepalive(
            move || crate::router::send_running(&runtime, &origin, &delegation),
            crate::running::heartbeat_period(),
        )
    }

    /// Releases the transit references nobody consumed: the end of the call, or of the result of a call.
    fn release_unconsumed(&self) {
        let Ok(transit) = self.runtime.transit() else {
            return;
        };
        let consumed = self.consumed.lock().unwrap_or_else(|poisoned| poisoned.into_inner()).clone();
        let scope = self.scope();
        for (key, value) in &self.values {
            if key == "@matter" || consumed.contains(key) {
                continue;
            }
            let pending: Vec<&Value> = match value {
                Value::Array(items) => items.iter().filter(|item| is_transit_ref(item)).collect(),
                other if is_transit_ref(other) => vec![other],
                _ => continue,
            };
            for reference in pending {
                if let Err(err) = transit.release(&self.runtime, reference, true, &scope) {
                    self.runtime.log(&format!("event=transit_cleanup_failed error={err}"));
                }
            }
        }
    }
}

impl Drop for Params {
    fn drop(&mut self) {
        self.release_unconsumed();
    }
}

/// The entry, or the ordered list of entries, bound under a name of the `@matter` input.
fn incoming_refs(key: &str, entry: &Value) -> Result<Vec<MatterRef>, Error> {
    let entries = match entry {
        Value::Array(list) => list.iter().collect(),
        single => vec![single],
    };
    entries
        .into_iter()
        .map(|item| {
            item.as_object().and_then(MatterRef::from_fields).ok_or_else(|| {
                Box::new(TransitError::new("type_mismatch", format!("matter parameter '{key}' is incomplete"))) as Error
            })
        })
        .collect()
}
