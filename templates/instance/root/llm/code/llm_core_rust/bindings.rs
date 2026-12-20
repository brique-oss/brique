/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

// The selected connection determines the BriqueSec key supplied to the wrapper at launch.

use std::sync::Arc;

use brique_wrapper::{BindingsFragment, Runtime, Value};

use crate::model_configuration::Snapshot;
use crate::capacity_errors::recorded;
use crate::{infer_request, infer_resolve, infer_configured};
use crate::tokens_count::tokens_count;

pub fn build_bindings(runtime: &Runtime, snapshot: Arc<Snapshot>) -> BindingsFragment {
    let serves = |name: &str| {
        let path = runtime.ctx_dir().join("capacity").join(format!("{name}.json"));
        let bytes = match std::fs::read(path) {
            Ok(bytes) => bytes,
            Err(error) if error.kind() == std::io::ErrorKind::NotFound => return false,
            Err(error) => panic!("read Capacity descriptor: {error}"),
        };
        let descriptor: Value = serde_json::from_slice(&bytes).expect("valid Capacity descriptor");
        descriptor["brique"]["wrapper"].as_str() == Some(runtime.wrapper_name())
    };
    let mut bindings = BindingsFragment::new();
    if serves("infer.resolve") {
        let snapshot = snapshot.clone();
        bindings = bindings.capacity("", "infer.resolve",
            recorded("infer_resolve", move |params| infer_resolve::infer_resolve(params, &snapshot)));
    }
    if serves("infer.configured") {
        let snapshot = snapshot.clone();
        bindings = bindings.capacity("", "infer.configured",
            recorded("infer_configured", move |params| infer_configured::infer_configured(params, &snapshot)));
    }
    if serves("infer.request") {
        let snapshot = snapshot.clone();
        bindings = bindings.capacity("", "infer.request",
            recorded("infer.request", move |params| infer_request::infer(params, &snapshot)));
    }
    if serves("tokens.count") {
        bindings = bindings.capacity("", "tokens.count",
            recorded("tokens_count", move |params| tokens_count(params, &snapshot)));
    }
    bindings
}
