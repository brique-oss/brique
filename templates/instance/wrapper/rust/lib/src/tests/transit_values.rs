/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The shared corpus of single values at the inline limit (vectors/transit_values.json): this runtime must agree with the
//! Python, Go and C++ ones.

use serde_json::{json, Value};

use super::transit::runtime_with;
use super::vector;
use crate::transit::{ref_kind, CallScope, TransitValue};
use crate::{Address, TRANSIT_INLINE_LIMIT};

#[test]
fn transit_value_vectors() {
    let corpus = vector("transit_values.json");
    assert_eq!(corpus["inline_limit_bytes"].as_u64().unwrap() as usize, TRANSIT_INLINE_LIMIT);
    let (runtime, root) = runtime_with(&[]);
    let transit = runtime.transit().unwrap();
    let instance = Address::user("child", "elsewhere"); // a capacity of another wrapper of the instance
    for case in corpus["cases"].as_array().unwrap() {
        let name = case["name"].as_str().unwrap();
        let (kind, spec) = case["value"].as_object().unwrap().iter().next().unwrap();
        let text = spec["repeat"].as_str().unwrap().repeat(spec["times"].as_u64().unwrap() as usize);
        let value = if kind == "text" { Value::String(text) } else { json!({ "t": text }) };
        let out = transit.emit(&runtime, TransitValue::Json(value.clone()), &instance, &CallScope::default()).unwrap();
        let form = if out == value { "inline" } else { ref_kind(&out).unwrap_or("other") };
        assert_eq!(form, case["form"].as_str().unwrap(), "{name}");
        if form == "file" {
            let back = transit.resolve(&runtime, &out, &CallScope::default()).unwrap();
            assert_eq!(back, TransitValue::Json(value), "{name}: the file holds the value");
        }
    }
    let _ = std::fs::remove_dir_all(root);
}
