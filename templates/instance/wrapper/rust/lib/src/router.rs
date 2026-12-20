/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Routes the messages of the engine. Responses and `wrapper_stop` stay outside the bounded work scheduler, so that a saturated
//! wrapper can still make progress; capacity and Matter work goes through it.

use std::panic::{catch_unwind, AssertUnwindSafe};
use std::sync::mpsc::{channel, RecvTimeoutError};
use std::sync::Arc;

use serde_json::{json, Map, Value};

use crate::duration::{max_duration, CallState};
use crate::errors::public;
use crate::matters::{write_value, Subscription};
use crate::registry::normalize_context;
use crate::scheduler::Lease;
use crate::{
    frame, Address, CallError, Envelope, Error, Intention, Outbound, Params, PublicError, Response, ResponseError, Runtime,
    CAP_MATTER_READ, CAP_MATTER_SUBSCRIBE, CAP_MATTER_UNSUBSCRIBE, CAP_MATTER_WRITE, CAP_WRAPPER_STOP, KIND_INTENTION,
    KIND_RESPONSE, MODE_WRAPPER, STATUS_ERROR, STATUS_OK, STATUS_RUNNING, TYPE_EXECUTION, TYPE_MATTER, TYPE_USER,
};

pub(crate) fn route(runtime: &Runtime, raw: &str) {
    let (envelope, delegation) = match frame::decode(raw) {
        Ok(decoded) => decoded,
        Err(err) => {
            runtime.log(&format!("event=incoming_message_rejected reason=invalid_json error={err}"));
            return;
        }
    };
    if envelope.kind == KIND_RESPONSE {
        if let Some(response) = envelope.response {
            let id = response.intention_id.clone();
            if !runtime.shared.correlator.resolve(response) {
                runtime.log(&format!("event=orphan_response intention_id={id}"));
            }
            return;
        }
    }
    let Some(intention) = envelope.intention.filter(|_| envelope.kind == KIND_INTENTION) else {
        runtime.log("event=incoming_message_rejected reason=invalid_envelope");
        return;
    };
    if intention.to.r#type == TYPE_EXECUTION && intention.to.cap == CAP_WRAPPER_STOP {
        runtime.request_stop();
        return;
    }
    let intention = Arc::new(intention);
    let key = work_key(runtime, &intention);
    let ordered = ordered(runtime, &intention);
    let Some(scheduler) = runtime.scheduler() else {
        return;
    };
    let (work_runtime, work_intention, work_delegation) = (runtime.clone(), intention.clone(), delegation.clone());
    let work = Box::new(move |lease: Arc<Lease>| handle(&work_runtime, work_intention, &work_delegation, lease));
    if !scheduler.submit(&key, ordered, work) {
        runtime.log(&format!("event=scheduler_overloaded queued={} key={key}", scheduler.queued()));
        // answered even when the intention does not ask for an answer, like every other call
        let refusal: Error = public("refused", "wrapper pending-work queue is full", "busy");
        send_failure(runtime, &intention, &delegation, refusal);
    }
}

/// Whether the work of an intention waits for the earlier work of its key: Matters are ordered per Matter, a capacity runs in
/// parallel unless it is declared serial.
fn ordered(runtime: &Runtime, intention: &Intention) -> bool {
    if intention.to.r#type != TYPE_USER {
        return true;
    }
    runtime
        .registry()
        .capacity(&relative_context(runtime, &intention.to.context), &intention.to.cap)
        .is_some_and(|binding| binding.serial)
}

fn work_key(runtime: &Runtime, intention: &Intention) -> String {
    let rel = relative_context(runtime, &intention.to.context);
    let name = if intention.to.r#type == TYPE_MATTER {
        if intention.to.cap == CAP_MATTER_SUBSCRIBE || intention.to.cap == CAP_MATTER_UNSUBSCRIBE {
            format!("subscription:{}", string_param(&intention.params, "sub_id"))
        } else {
            string_param(&intention.params, "matter_id")
        }
    } else {
        intention.to.cap.clone()
    };
    format!("{}:{rel}:{name}", intention.to.r#type)
}

/// The `@matter` parameter map: each entry of `intention.matters` under its `repr`, or its `id` when `repr` is missing. An
/// entry without a non-empty context and id is not a reference and is ignored. Several Matters under one name are an ordered
/// list under that name, in the order of the array (Wrapper.md §10.1).
pub(crate) fn incoming_matter_params(matters: &[Value]) -> Map<String, Value> {
    let mut out = Map::new();
    for matter in matters {
        let Some(entry) = matter.as_object() else { continue };
        let Some(reference) = wire_reference(entry) else { continue };
        let repr = entry.get("repr").and_then(Value::as_str).map(str::trim).unwrap_or("");
        let name = if repr.is_empty() { reference["id"].as_str().unwrap_or_default().to_string() } else { repr.to_string() };
        match out.get_mut(&name) {
            None => {
                out.insert(name, reference);
            }
            Some(Value::Array(list)) => list.push(reference),
            Some(held) => {
                let first = held.take();
                *held = Value::Array(vec![first, reference]);
            }
        }
    }
    out
}

/// The wire form `{"context","id"[,"mode"]}` of a Matter reference: context and id non-empty strings (surrounding whitespace
/// ignored), mode a string when present.
pub(crate) fn wire_reference(entry: &Map<String, Value>) -> Option<Value> {
    let context = entry.get("context")?.as_str()?.trim();
    let id = entry.get("id")?.as_str()?.trim();
    let mode = match entry.get("mode") {
        None | Some(Value::Null) => "",
        Some(Value::String(mode)) => mode.trim(),
        Some(_) => return None,
    };
    if context.is_empty() || id.is_empty() {
        return None;
    }
    let mut reference = Map::new();
    reference.insert("context".into(), json!(context));
    reference.insert("id".into(), json!(id));
    if !mode.is_empty() {
        reference.insert("mode".into(), json!(mode));
    }
    Some(Value::Object(reference))
}

fn handle(runtime: &Runtime, intention: Arc<Intention>, delegation: &str, lease: Arc<Lease>) {
    let call = Arc::new(CallState::default());
    // A panic of hosted code answers the caller with a bounded internal failure instead of leaving it waiting for a response
    // that would never come.
    let outcome = catch_unwind(AssertUnwindSafe(|| match intention.to.r#type.as_str() {
        TYPE_USER => {
            let limit = max_duration(&relative_context(runtime, &intention.to.context), &intention.to.cap);
            // Past its maximum duration the caller is answered at once; the hosted code keeps its slot until it returns.
            let (stop, stopped) = channel::<()>();
            let (watch_runtime, watch_intention, watch_delegation, watch_call) =
                (runtime.clone(), intention.clone(), delegation.to_string(), call.clone());
            let watcher = std::thread::Builder::new().name("brique-max-duration".into()).spawn(move || {
                if let Err(RecvTimeoutError::Timeout) = stopped.recv_timeout(limit) {
                    if watch_call.claim() {
                        let timeout = public("timeout", "capacity exceeded its maximum duration", "max_duration_exceeded");
                        send_failure(&watch_runtime, &watch_intention, &watch_delegation, timeout);
                    }
                }
            });
            let result = execute(runtime, &intention, delegation, &lease, &call);
            drop(stop);
            if let Ok(watcher) = watcher {
                let _ = watcher.join();
            }
            if call.claim() {
                send_result(runtime, &intention, delegation, result);
            } else {
                runtime.log(&format!(
                    "event=late_result_dropped intention_id={} cap={}",
                    intention.intention_id, intention.to.cap
                ));
            }
        }
        TYPE_MATTER => handle_matter(runtime, &intention, delegation, &lease),
        _ => {
            send_failure(runtime, &intention, delegation, public("invalid", "unsupported wrapper intention", "unsupported_type"))
        }
    }));
    if let Err(panic) = outcome {
        let what = panic
            .downcast_ref::<&str>()
            .map(|text| text.to_string())
            .or_else(|| panic.downcast_ref::<String>().cloned())
            .unwrap_or_else(|| "panic".into());
        if call.claim() {
            send_failure(runtime, &intention, delegation, format!("handler panic: {what}").into());
        }
    }
}

fn execute(
    runtime: &Runtime,
    intention: &Arc<Intention>,
    delegation: &str,
    lease: &Arc<Lease>,
    call: &Arc<CallState>,
) -> Result<Map<String, Value>, Error> {
    let context = relative_context(runtime, &intention.to.context);
    let binding = runtime
        .registry()
        .capacity(&context, &intention.to.cap)
        .ok_or_else(|| public("not_found", &format!("unknown wrapper capacity {}", intention.to.cap), "unknown_cap"))?;
    let mut values = intention.params.clone();
    let matters = incoming_matter_params(&intention.matters);
    if !matters.is_empty() {
        values.insert("@matter".into(), Value::Object(matters));
    }
    let params = Params::new(values, runtime.clone(), intention.clone(), delegation.to_string(), Some(lease.clone()))
        .with_call(call.clone());
    let value = (binding.handler)(&params)?;
    Ok(normalize_result(value))
}

/// A handler's value as a response payload: nothing is `{"ok": true}`, an object is itself, anything else is `{"result": ...}`.
pub(crate) fn normalize_result(value: Value) -> Map<String, Value> {
    match value {
        Value::Null => {
            let mut out = Map::new();
            out.insert("ok".into(), json!(true));
            out
        }
        Value::Object(map) => map,
        other => {
            let mut out = Map::new();
            out.insert("result".into(), other);
            out
        }
    }
}

fn handle_matter(runtime: &Runtime, intention: &Arc<Intention>, delegation: &str, lease: &Arc<Lease>) {
    let rel = relative_context(runtime, &intention.to.context);
    let matter_id = string_param(&intention.params, "matter_id");
    let matters = &runtime.shared.matters;
    match intention.to.cap.as_str() {
        CAP_MATTER_READ => send_result(runtime, intention, delegation, matters.read(runtime, &rel, &matter_id)),
        CAP_MATTER_WRITE => {
            let outbound = Outbound::scoped(runtime.clone(), intention.clone(), delegation.to_string(), Some(lease.clone()));
            let result =
                write_value(&intention.params).and_then(|value| matters.write(runtime, &rel, &matter_id, value, &outbound));
            send_result(runtime, intention, delegation, result);
        }
        CAP_MATTER_SUBSCRIBE => {
            let mut id = string_param(&intention.params, "sub_id");
            if id.is_empty() {
                id = crate::ids::new_id();
            }
            let target = match intention.params.get("target").and_then(Value::as_object) {
                Some(raw) => Address::new(string_param(raw, "context"), string_param(raw, "cap"), string_param(raw, "type")),
                None => intention.from.clone(),
            };
            if matter_id.is_empty() || target.context.is_empty() || target.cap.is_empty() || target.r#type.is_empty() {
                let refusal =
                    public("invalid", "matter_id and a complete notification target are required", "invalid_subscription");
                send_failure(runtime, intention, delegation, refusal);
                return;
            }
            let subscription = Subscription {
                id: id.clone(),
                matter_id: matter_id.clone(),
                context: rel,
                target,
                owner: intention.from.clone(),
            };
            let result = matters.add(subscription).map(|()| {
                object(&[
                    ("ok", json!(true)),
                    ("matter_id", json!(matter_id)),
                    ("sub_id", json!(id)),
                    ("substance_mode", json!(MODE_WRAPPER)),
                ])
            });
            send_result(runtime, intention, delegation, result);
        }
        CAP_MATTER_UNSUBSCRIBE => {
            let id = string_param(&intention.params, "sub_id");
            if matter_id.is_empty() || id.is_empty() {
                send_failure(
                    runtime,
                    intention,
                    delegation,
                    public("invalid", "matter_id and sub_id are required", "invalid_subscription"),
                );
                return;
            }
            let result = matters.remove(&id, &intention.from).map(|removed| {
                object(&[
                    ("ok", json!(true)),
                    ("matter_id", json!(matter_id)),
                    ("sub_id", json!(id)),
                    ("removed", json!(removed)),
                    ("substance_mode", json!(MODE_WRAPPER)),
                ])
            });
            send_result(runtime, intention, delegation, result);
        }
        _ => send_failure(
            runtime,
            intention,
            delegation,
            public("invalid", "unsupported wrapper matter operation", "unsupported_matter_cap"),
        ),
    }
}

fn object(fields: &[(&str, Value)]) -> Map<String, Value> {
    fields.iter().map(|(key, value)| (key.to_string(), value.clone())).collect()
}

fn reply(runtime: &Runtime, intention: &Intention, delegation: &str, status: &str) -> Response {
    Response {
        intention_id: intention.intention_id.clone(),
        to: intention.from.clone(),
        from: Address::new(
            response_from_context(runtime, &intention.to.context),
            intention.to.cap.clone(),
            intention.to.r#type.clone(),
        ),
        identity: response_identity(runtime.wrapper_name(), delegation),
        status: status.into(),
        payload: Map::new(),
        error: None,
    }
}

fn send(runtime: &Runtime, response: Response, delegation: &str) {
    if let Err(err) = runtime.shared.transport.send(&Envelope::response(response), delegation) {
        runtime.log(&format!("event=response_send_failed error={err}"));
    }
}

/// Every capacity and Matter call is answered, as in every wrapper runtime (Wrapper.md §14, "Answers"): the engine correlates the
/// answer of a call it delivered even when the intention does not ask for one.
fn send_result(runtime: &Runtime, intention: &Intention, delegation: &str, result: Result<Map<String, Value>, Error>) {
    match result {
        Ok(payload) => {
            let mut response = reply(runtime, intention, delegation, STATUS_OK);
            response.payload = payload;
            send(runtime, response, delegation);
        }
        Err(err) => send_failure(runtime, intention, delegation, err),
    }
}

/// How a failure is answered, as in every runtime: a [`CallError`] (the typed error of a call the capacity made, or one it raised
/// on purpose) travels up unchanged; a [`PublicError`] and a [`crate::TransitError`] give their code and reason; any other error
/// is a generic `internal` failure carrying an `error_id`, its text kept in the log only.
fn send_failure(runtime: &Runtime, intention: &Intention, delegation: &str, err: Error) {
    let mut details = Map::new();
    let (code, message) = if let Some(failure) = err.downcast_ref::<CallError>() {
        details = failure.details.clone();
        (failure.code.clone(), failure.message.clone())
    } else if let Some(public) = err.downcast_ref::<PublicError>() {
        details.insert("reason".into(), json!(public.reason));
        (public.code.clone(), public.message.clone())
    } else if let Some(transit) = err.downcast_ref::<crate::TransitError>() {
        details.insert("reason".into(), json!(transit.reason));
        (transit.code().to_string(), transit.message.clone())
    } else {
        let error_id = crate::ids::new_id();
        let (message, reason) = if intention.to.r#type == TYPE_MATTER {
            ("wrapper matter operation failed", "wrapper_matter_failed")
        } else {
            ("wrapper capacity failed", "wrapper_capacity_failed")
        };
        runtime.log(&format!("event=work_failed error_id={error_id} error={err}"));
        details.insert("reason".into(), json!(reason));
        details.insert("error_id".into(), json!(error_id));
        ("internal".to_string(), message.to_string())
    };
    let mut response = reply(runtime, intention, delegation, STATUS_ERROR);
    response.error = Some(ResponseError { origin: "wrapper".into(), code, message, details });
    send(runtime, response, delegation);
}

/// The message a capacity sends to say it is still working (vectors/running_response.json): it answers the intention being
/// served, with no payload.
pub(crate) fn running_response(runtime: &Runtime, intention: &Intention, delegation: &str) -> Response {
    reply(runtime, intention, delegation, STATUS_RUNNING)
}

pub(crate) fn send_running(runtime: &Runtime, intention: &Intention, delegation: &str) -> Result<(), Error> {
    let response = running_response(runtime, intention, delegation);
    runtime.shared.transport.send(&Envelope::response(response), delegation).map_err(Into::into)
}

fn response_identity(wrapper_name: &str, delegation: &str) -> Map<String, Value> {
    if !delegation.is_empty() {
        return Map::new();
    }
    object(&[("id", json!(wrapper_name)), ("kind", json!("wrapper"))])
}

/// The context an intention is addressed to, relative to the wrapper root.
pub(crate) fn relative_context(runtime: &Runtime, raw: &str) -> String {
    let prefix = format!("@wrapper_{}:/", runtime.wrapper_name());
    normalize_context(raw.strip_prefix(&prefix).unwrap_or(raw))
}

/// The `from.context` of a response: the relative context when the intention was addressed through this wrapper, "" otherwise.
fn response_from_context(runtime: &Runtime, raw: &str) -> String {
    let prefix = format!("@wrapper_{}:/", runtime.wrapper_name());
    raw.strip_prefix(&prefix).map(normalize_context).unwrap_or_default()
}

fn string_param(params: &Map<String, Value>, key: &str) -> String {
    params.get(key).and_then(Value::as_str).map(str::trim).unwrap_or("").to_string()
}
