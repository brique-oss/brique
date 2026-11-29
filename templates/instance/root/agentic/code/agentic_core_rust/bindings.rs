/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The capacities this wrapper serves: each one its descriptor names (brique.wrapper), in /root/agentic or in its subcontexts memory and requirement.
//! agentic_core_python and agentic_core_rust each serve the capacities given to them, so that the runtime knows which calls stay in
//! this process and which go to the other wrapper. A change of mapping takes effect when the wrappers restart.

use std::io::Write;
use std::path::Path;

use brique_wrapper::{json, BindingsFragment, CallError, HandlerResult, Map, Params, Runtime, Value};

use crate::capacities::{Capacity, CAPACITIES};
use crate::real::RealPort;

/// The directory of /root/agentic, where the descriptors of the capacities are: <ctx_dir> when the wrapper runs from its build
/// directory, else found from this source tree.
fn agentic_dir(runtime: &Runtime) -> std::path::PathBuf {
    let from_runtime = runtime.ctx_dir().to_path_buf();
    if from_runtime.join("capacity").is_dir() {
        return from_runtime;
    }
    Path::new(env!("CARGO_MANIFEST_DIR")).join("../..")
}

/// A capacity is bound in the wrapper its descriptor names.
fn served_here(agentic: &Path, context: &str, name: &str, wrapper: &str) -> bool {
    let path = agentic.join(context).join("capacity").join(format!("{name}.json"));
    let Ok(text) = std::fs::read_to_string(path) else { return false };
    let Ok(descriptor) = serde_json::from_str::<Value>(&text) else { return false };
    wrapper.is_empty() || descriptor.get("brique").and_then(|b| b.get("wrapper")).and_then(Value::as_str) == Some(wrapper)
}

/// The detail of an unexpected failure goes to a file of the wrapper's working directory: the process error stream may be discarded.
fn record_unexpected(name: &str, kind: &str, text: &str) {
    let seconds = std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).map(|d| d.as_secs() as i64).unwrap_or(0);
    let at = crate::substrate::ids::iso_millis(seconds * 1000);
    let at = format!("{}Z", &at[..19]);
    let line = json!({"at": at, "capacity": name, "type": kind, "error": text, "traceback": ""});
    let path = Path::new(&std::env::var("BRIQUE_WORKDIR").unwrap_or_else(|_| ".".into())).join("unexpected_errors.jsonl");
    if let Ok(mut file) = std::fs::OpenOptions::new().create(true).append(true).open(path) {
        let _ = writeln!(file, "{line}");
    }
}

/// The parameters as plain values: the transit references (@file, @object) resolved, once. "@matter" stays as it came.
fn resolve(params: &Params) -> Result<Value, brique_wrapper::Error> {
    let mut out = Map::new();
    for (name, raw) in params.raw() {
        let value = if name == "@matter" { raw.clone() } else { params.value(name)? };
        out.insert(name.clone(), value);
    }
    Ok(Value::Object(out))
}

/// Bind a capacity so that its expected errors reach the caller as typed errors: an AgenticError carries its code, its reason and its
/// details; any other failure stays unexpected (the runtime answers it with a generic failure and an error_id).
fn typed(context: &'static str, name: &'static str, capacity: Capacity) -> impl Fn(&Params) -> HandlerResult + Send + Sync {
    move |params: &Params| {
        let port = RealPort::of_call(params, context, name);
        let values = resolve(params)?;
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

pub fn build_bindings(runtime: &Runtime) -> BindingsFragment {
    let agentic = agentic_dir(runtime);
    let wrapper = runtime.wrapper_name().to_string();
    let mut fragment = BindingsFragment::new();
    for (context, name, capacity) in CAPACITIES {
        if served_here(&agentic, context, name, &wrapper) {
            fragment = fragment.capacity(*context, *name, typed(context, name, *capacity));
        }
    }
    fragment
}
