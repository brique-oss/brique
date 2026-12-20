/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::io::Write;
use std::path::Path;
use brique_wrapper::{json, CallError, HandlerResult, Map, Params, Value};
use crate::bindings::Capacity;
use crate::real::RealPort;

const UNEXPECTED_ERRORS_MAX_BYTES: u64 = 1 << 20;

/// The detail of an unexpected failure goes to a file of the wrapper's working directory: the process error stream may be discarded.
fn record_unexpected(name: &str, kind: &str, text: &str) {
    let seconds = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|d| d.as_secs() as i64).unwrap_or(0);
    let at = crate::substrate::ids::iso_millis(seconds * 1000);
    let at = format!("{}Z", &at[..19]);
    let line = json!({"at": at, "capacity": name, "type": kind, "error": text, "traceback": ""});
    let path = Path::new(&std::env::var("BRIQUE_WORKDIR").unwrap_or_else(|_| ".".into())).join("unexpected_errors.jsonl");
    // Bounded like the wrapper log (Wrapper.md §14): 1 MiB, one previous file kept.
    if std::fs::metadata(&path).map(|meta| meta.len() >= UNEXPECTED_ERRORS_MAX_BYTES).unwrap_or(false) {
        let _ = std::fs::rename(&path, path.with_extension("jsonl.1"));
    }
    if let Ok(mut file) = std::fs::OpenOptions::new().create(true).append(true).open(&path) {
        let _ = writeln!(file, "{line}");
    }
}

/// The parameters as plain values: the transit references (@file, @object) resolved, once. "@matter" stays as it came.
pub(crate) fn resolve(params: &Params) -> Result<Map<String, Value>, brique_wrapper::Error> {
    let mut out = Map::new();
    for (name, raw) in params.raw() {
        let value = if name == "@matter" { raw.clone() } else { params.value(name)? };
        out.insert(name.clone(), value);
    }
    Ok(out)
}

/// Bind a capacity so that its expected errors reach the caller as typed errors: an AgenticError carries its code, its reason and its
/// details; any other failure stays unexpected (the runtime answers it with a generic failure and an error_id).
pub(crate) fn typed(context: &'static str, name: &'static str, capacity: Capacity) -> impl Fn(&Params) -> HandlerResult + Send + Sync {
    move |params: &Params| {
        // A thread of the wrapper's pool runs one work after another: no role of an earlier work stays on it.
        crate::substrate::inference_window::forget_role();
        let port = RealPort::of_call(params, context, name);
        let values = Value::Object(resolve(params)?);
        match capacity(&port, &values) {
            Ok(payload) => Ok(Value::Object(payload)),
            Err(fault) if fault.is_agentic() => {
                let mut details = fault.details.clone();
                details.insert("reason".into(), json!(fault.reason));
                Err(Box::new(CallError::new(fault.code().to_string(), fault.message.clone(), details)))
            }
            Err(fault) => {
                record_unexpected(name, &fault.class, &fault.message);
                Err(fault.text().into())
            }
        }
    }
}
