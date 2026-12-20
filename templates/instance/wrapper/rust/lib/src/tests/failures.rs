/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The shared corpus of parameter failures (vectors/failures.json): this runtime must agree with the Python, Go and C++ ones.

use std::path::{Path, PathBuf};

use serde_json::{Map, Value};

use super::transit::params;
use super::vector;
use crate::transit::{CallScope, TransitValue};
use crate::{BindingsFragment, Error, Runtime, RuntimeConfig, TransitError};

/// A fresh instance whose boundary context is `/root` (a canonical directory), and a directory outside it.
struct Instance {
    runtime: Runtime,
    root: PathBuf,
    outside: PathBuf,
    transit: PathBuf,
}

impl Instance {
    fn new(wrapper: &str) -> Instance {
        let fresh = |label: &str| {
            let dir = std::env::temp_dir().join(format!("brique-rust-failures-{label}-{}", crate::ids::new_id()));
            std::fs::create_dir_all(&dir).unwrap();
            std::fs::canonicalize(&dir).unwrap()
        };
        let (root, outside) = (fresh("root"), fresh("outside"));
        let runtime = Runtime::with_config(RuntimeConfig {
            ctx_dir: root.clone(),
            ctx_id: "/root".into(),
            wrapper_name: wrapper.into(),
            url: None,
        });
        runtime.preset_registry(BindingsFragment::new());
        runtime.transit().unwrap();
        let transit = root.join("tmp").join(format!("wrapper_{wrapper}")).join("transit");
        Instance { runtime, root, outside, transit }
    }

    fn path(&self, template: &str) -> String {
        template
            .replace("{transit}", &self.transit.to_string_lossy())
            .replace("{root}", &self.root.to_string_lossy())
            .replace("{outside}", &self.outside.to_string_lossy())
    }

    fn prepare(&self, case: &Value) {
        for (template, content) in case.get("create").and_then(Value::as_object).cloned().unwrap_or_default() {
            let target = PathBuf::from(self.path(&template));
            std::fs::create_dir_all(target.parent().unwrap()).unwrap();
            let data = match content.get("hex").and_then(Value::as_str) {
                Some(hex) => {
                    let hex: String = hex.chars().filter(|c| !c.is_whitespace()).collect();
                    (0..hex.len()).step_by(2).map(|i| u8::from_str_radix(&hex[i..i + 2], 16).unwrap()).collect()
                }
                None => content["text"].as_str().unwrap().as_bytes().to_vec(),
            };
            std::fs::write(&target, data).unwrap();
        }
        for (template, pointed) in case.get("link").and_then(Value::as_object).cloned().unwrap_or_default() {
            let link = PathBuf::from(self.path(&template));
            std::fs::create_dir_all(link.parent().unwrap()).unwrap();
            std::os::unix::fs::symlink(self.path(pointed.as_str().unwrap()), &link).unwrap();
        }
    }

    fn reference(&self, case: &Value) -> Value {
        let mut out = Map::new();
        for (key, value) in case["ref"].as_object().unwrap() {
            let value = match value.as_str() {
                Some(text) => Value::String(self.path(text)),
                None => value.clone(),
            };
            out.insert(key.clone(), value);
        }
        Value::Object(out)
    }
}

impl Drop for Instance {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.root);
        let _ = std::fs::remove_dir_all(&self.outside);
    }
}

fn check_failure(name: &str, err: Error, expect: &Value) {
    let Some(transit) = err.downcast_ref::<TransitError>() else {
        panic!("{name}: want a typed transit error, got {err}");
    };
    assert_eq!(transit.reason, expect["reason"].as_str().unwrap(), "{name}: {}", transit.message);
    assert_eq!(transit.code(), expect["code"].as_str().unwrap(), "{name}");
}

#[test]
fn failure_vectors_references() {
    let corpus = vector("failures.json");
    let wrapper = corpus["wrapper"].as_str().unwrap();
    let cases = corpus["object"].as_array().unwrap().iter().chain(corpus["file"].as_array().unwrap());
    for case in cases {
        let name = case["name"].as_str().unwrap();
        let instance = Instance::new(wrapper);
        instance.prepare(case);
        let reference = instance.reference(case);
        let transit = instance.runtime.transit().unwrap();
        let resolved = transit.resolve(&instance.runtime, &reference, &CallScope::default());
        match case.get("value") {
            Some(value) => {
                assert_eq!(resolved.unwrap_or_else(|err| panic!("{name}: {err}")), TransitValue::Json(value.clone()), "{name}");
                let read = reference["@file"].as_str().unwrap();
                assert!(std::fs::symlink_metadata(read).is_err(), "{name}: the file read is deleted");
            }
            None => check_failure(name, resolved.err().unwrap_or_else(|| panic!("{name}: resolved")), &case["expect"]),
        }
        let kept: Vec<&str> = case.get("kept").and_then(Value::as_array).map(|k| k.iter().filter_map(Value::as_str).collect()).unwrap_or_default();
        if !kept.is_empty() {
            // a received parameter the capacity did not read
            let _ = transit.release(&instance.runtime, &reference, true, &CallScope::default());
        }
        for path in kept {
            assert!(std::fs::symlink_metadata(Path::new(&instance.path(path))).is_ok(), "{name}: {path} is kept");
        }
    }
}

#[test]
fn failure_vectors_parameters() {
    let corpus = vector("failures.json");
    let wrapper = corpus["wrapper"].as_str().unwrap();
    for case in corpus["parameter"].as_array().unwrap() {
        let name = case["name"].as_str().unwrap();
        let instance = Instance::new(wrapper);
        let incoming = params(&instance.runtime, case["params"].clone());
        let err = incoming.value(case["get"].as_str().unwrap()).err().unwrap_or_else(|| panic!("{name}: resolved"));
        check_failure(name, err, &case["expect"]);
    }
}
