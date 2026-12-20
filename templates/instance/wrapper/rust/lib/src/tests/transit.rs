/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The transit (Wrapper.md §17.3) and the shared corpus vectors/transit_lists.json.

use std::path::PathBuf;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use serde_json::{json, Map, Value};

use super::vector;
use crate::http::LeaseHttp;
use crate::transit::{is_transit_ref, matter_entries, ref_kind, CallScope, TransitValue};
use crate::{
    Address, BindingsFragment, Error, Intention, MatterRef, Params, Runtime, RuntimeConfig, TransitError, TRANSIT_INLINE_LIMIT,
    TYPE_USER,
};

/// A wrapper `test` whose boundary context is `/root` in a fresh directory, with the given capacities bound.
pub(super) fn runtime_with(bound: &[(&str, &str)]) -> (Runtime, PathBuf) {
    let root = std::env::temp_dir().join(format!("brique-rust-transit-{}", crate::ids::new_id()));
    std::fs::create_dir_all(&root).unwrap();
    let runtime = Runtime::with_config(RuntimeConfig {
        ctx_dir: root.clone(),
        ctx_id: "/root".into(),
        wrapper_name: "test".into(),
        url: None,
    });
    let mut fragment = BindingsFragment::new();
    for (context, name) in bound {
        fragment = fragment.capacity(*context, *name, |_| Ok(Value::Null));
    }
    runtime.preset_registry(fragment);
    runtime.transit().unwrap();
    (runtime, root)
}

pub(super) fn params(runtime: &Runtime, values: Value) -> Params {
    Params::new(values.as_object().unwrap().clone(), runtime.clone(), Arc::new(Intention::default()), String::new(), None)
}

fn files_left(runtime: &Runtime) -> usize {
    std::fs::read_dir(runtime.transit().unwrap().directory()).unwrap().count()
}

struct FakeHttp {
    uploaded: Mutex<Vec<u8>>,
}

impl LeaseHttp for FakeHttp {
    fn put(&self, url: &str, data: &[u8], _timeout: Duration) -> Result<Map<String, Value>, Error> {
        assert!(url.starts_with("http://matter.invalid/upload?tok=s%2Fcret"), "{url}");
        *self.uploaded.lock().unwrap() = data.to_vec();
        Ok(json!({"revision": 2}).as_object().unwrap().clone())
    }
    fn get(&self, _url: &str, _limit: usize, _timeout: Duration) -> Result<Vec<u8>, Error> {
        Ok(self.uploaded.lock().unwrap().clone())
    }
}

/// An engine of Matters for the transient carriers: create, open an upload lease, read, guarded delete.
fn fake_matters(runtime: &Runtime, payload: Arc<Mutex<Vec<u8>>>, calls: Arc<Mutex<Vec<String>>>) {
    let transit = runtime.transit().unwrap();
    transit.set_http(Arc::new(FakeHttp { uploaded: Mutex::new(Vec::new()) }));
    let created = Arc::new(Mutex::new(0));
    transit.set_matter_invoke(Arc::new(move |_context: &str, cap: &str, params: Map<String, Value>| {
        calls.lock().unwrap().push(cap.to_string());
        let answer = match cap {
            "matter.create" => {
                *created.lock().unwrap() += 1;
                json!({"matter_id": format!("transit-{}", created.lock().unwrap()), "revision": 1})
            }
            "matter.write" => json!({"http_data": {"base_url": "http://matter.invalid/", "path": "/upload", "tok": "s/cret"}}),
            "matter.read" => json!({
                "brique": {"transient": true, "revision": 2},
                "data": {"kind": "inline", "encoding": "base64", "bytes": crate::ids::base64_encode(&payload.lock().unwrap())},
            }),
            "matter.delete" => {
                assert_eq!(params["expected_revision"], 2, "a guarded delete");
                assert_eq!(params["expected_byte_size"], payload.lock().unwrap().len(), "a guarded delete");
                json!({"ok": true})
            }
            other => panic!("unexpected capacity {other}"),
        };
        Ok(answer.as_object().unwrap().clone())
    }));
}

/// A value from its spec in the corpus.
fn make_value(spec: &Value) -> Value {
    match spec {
        Value::Object(object) => {
            if let Some(n) = object.get("text").and_then(Value::as_u64) {
                return json!("x".repeat(n as usize));
            }
            if let Some(n) = object.get("object").and_then(Value::as_u64) {
                return json!({"k": "x".repeat(n as usize)});
            }
            if let Some(list) = object.get("list") {
                return make_value(list);
            }
            if let Some(repeat) = object.get("repeat") {
                let times = object["times"].as_u64().unwrap() as usize;
                return Value::Array((0..times).map(|_| make_value(repeat)).collect());
            }
            spec.clone()
        }
        Value::Array(items) => Value::Array(items.iter().map(make_value).collect()),
        other => other.clone(),
    }
}

#[test]
fn list_vectors_locality() {
    let corpus = vector("transit_lists.json");
    assert_eq!(corpus["inline_limit_bytes"].as_u64().unwrap() as usize, TRANSIT_INLINE_LIMIT);
    let bound: Vec<(String, String)> = corpus["locality"]["bound"]
        .as_array()
        .unwrap()
        .iter()
        .map(|pair| (pair[0].as_str().unwrap().to_string(), pair[1].as_str().unwrap().to_string()))
        .collect();
    let pairs: Vec<(&str, &str)> = bound.iter().map(|(c, n)| (c.as_str(), n.as_str())).collect();
    let (runtime, _) = runtime_with(&pairs);
    let transit = runtime.transit().unwrap();
    for case in corpus["locality"]["cases"].as_array().unwrap() {
        let target = Address::user(case["context"].as_str().unwrap(), case["cap"].as_str().unwrap());
        assert_eq!(transit.same_wrapper(&runtime, &target), case["local"].as_bool().unwrap(), "{case}");
    }
}

#[test]
fn list_vectors_emit() {
    let corpus = vector("transit_lists.json");
    for case in corpus["emit"].as_array().unwrap() {
        let name = case["name"].as_str().unwrap();
        let (runtime, target) = match case["target"].as_str().unwrap() {
            "local" => (runtime_with(&[("", "consume")]).0, Address::user("/root", "consume")),
            "instance" => (runtime_with(&[]).0, Address::user("child", "consume")),
            _ => {
                let (runtime, _) = runtime_with(&[]);
                fake_matters(&runtime, Arc::new(Mutex::new(Vec::new())), Arc::new(Mutex::new(Vec::new())));
                (runtime, Address::user("@ext_peer:/root/work", "consume"))
            }
        };
        let out =
            runtime.transit().unwrap().emit(&runtime, make_value(&case["list"]).into(), &target, &CallScope::default()).unwrap();
        let (form, elements) = match ref_kind(&out) {
            Some(kind) => (kind.to_string(), Vec::new()),
            None => {
                let elements: Vec<String> = out
                    .as_array()
                    .map(|items| items.iter().map(|item| ref_kind(item).unwrap_or("inline").to_string()).collect())
                    .unwrap_or_default();
                let form = if elements.iter().any(|kind| kind != "inline") { "elements" } else { "inline" };
                (form.to_string(), elements)
            }
        };
        assert_eq!(form, case["expect"]["form"].as_str().unwrap(), "{name}: elements {elements:?}");
        if form == "elements" {
            let want: Vec<String> =
                case["expect"]["elements"].as_array().unwrap().iter().map(|v| v.as_str().unwrap().to_string()).collect();
            assert_eq!(elements, want, "{name}");
        }
    }
}

#[test]
fn list_vectors_receive() {
    let corpus = vector("transit_lists.json");
    for case in corpus["receive"].as_array().unwrap() {
        let name = case["name"].as_str().unwrap();
        let (runtime, _) = runtime_with(&[]);
        let transit = runtime.transit().unwrap();
        let (mut files, mut objects) = (0, 0);
        let mut raw = Vec::new();
        for element in case["elements"].as_array().unwrap() {
            if let Some(content) = element.get("file") {
                raw.push(transit.write_file(serde_json::to_vec(content).unwrap(), "json").unwrap());
                files += 1;
            } else if let Some(content) = element.get("object") {
                let id = format!("obj_vector_{objects}");
                transit.post_object(&id, TransitValue::Json(content.clone()));
                raw.push(json!({"@object": id, "wrapper": "test", "type": ""}));
                objects += 1;
            } else {
                raw.push(element["plain"].clone());
            }
        }
        {
            let params = params(&runtime, json!({"parts": raw}));
            for _ in 0..2 {
                // the second read is the memoized one
                assert_eq!(params.value("parts").unwrap(), case["expect"], "{name}");
            }
        }
        assert_eq!((files_left(&runtime), transit.objects_left()), (0, 0), "{name}: references left behind");
        if let Some(consumed) = case.get("consumed") {
            assert_eq!((consumed["files"].as_u64().unwrap(), consumed["objects"].as_u64().unwrap()), (files, objects), "{name}");
        }
    }
}

#[test]
fn list_vectors_incoming_matters() {
    let corpus = vector("transit_lists.json");
    let (runtime, _) = runtime_with(&[]);
    for case in corpus["incoming_matters"].as_array().unwrap() {
        let name = case["name"].as_str().unwrap();
        let incoming = crate::router::incoming_matter_params(case["matters"].as_array().unwrap());
        let params = params(&runtime, json!({"@matter": incoming}));
        for (key, want) in case["expect"].as_object().unwrap() {
            let got: Vec<String> = params.matters(key).unwrap().iter().map(|r| format!("{}/{}", r.context, r.id)).collect();
            assert_eq!(json!(got), *want, "{name}: {key}");
        }
        for (key, want) in case.get("single").and_then(Value::as_object).cloned().unwrap_or_default() {
            match params.matter(&key) {
                Err(err) if want == "type_mismatch" => {
                    assert_eq!(err.downcast_ref::<TransitError>().unwrap().reason, "type_mismatch")
                }
                result => {
                    let reference = result.unwrap();
                    assert_eq!(format!("{}/{}", reference.context, reference.id), want.as_str().unwrap(), "{name}");
                }
            }
        }
        for key in case.get("absent").and_then(Value::as_array).cloned().unwrap_or_default() {
            let err = params.matters(key.as_str().unwrap()).unwrap_err();
            assert_eq!(err.downcast_ref::<TransitError>().unwrap().reason, "not_found", "{name}");
        }
    }
}

#[test]
fn list_vectors_outgoing_matters() {
    let corpus = vector("transit_lists.json");
    let reference = |spec: &Value| {
        let text = spec["matter"].as_str().unwrap();
        let cut = text.rfind('/').unwrap();
        MatterRef::new(&text[..cut], &text[cut + 1..])
    };
    for case in corpus["outgoing_matters"].as_array().unwrap() {
        let name = case["name"].as_str().unwrap();
        let unrepresentable = case.get("unrepresentable_in").and_then(Value::as_array).cloned().unwrap_or_default();
        if unrepresentable.contains(&json!("rust")) {
            // the API types Matter references apart from the other values: a list mixing them cannot be written
            continue;
        }
        let mut matters: Map<String, Value> = Map::new();
        let mut rest = Vec::new();
        for (key, value) in case["params"].as_object().unwrap() {
            let references: Vec<MatterRef> = match value {
                Value::Array(items) if items.iter().all(|item| item.get("matter").is_some()) => {
                    items.iter().map(reference).collect()
                }
                Value::Object(object) if object.contains_key("matter") => vec![reference(value)],
                _ => {
                    rest.push(key.clone());
                    continue;
                }
            };
            for entry in matter_entries(key, &references).unwrap() {
                let repr = entry["repr"].as_str().unwrap().to_string();
                let text = format!("{}/{}", entry["context"].as_str().unwrap(), entry["id"].as_str().unwrap());
                matters.entry(repr).or_insert_with(|| json!([])).as_array_mut().unwrap().push(json!(text));
            }
        }
        assert_eq!(Value::Object(matters), case["expect"]["matters"], "{name}");
        assert_eq!(json!(rest), case["expect"]["params"], "{name}");
    }
}

#[test]
fn a_transient_matter_round_trips_through_the_lease_and_a_guarded_delete() {
    let (runtime, _) = runtime_with(&[]);
    let payload = Arc::new(Mutex::new(Vec::new()));
    let calls = Arc::new(Mutex::new(Vec::new()));
    fake_matters(&runtime, payload.clone(), calls.clone());
    let value = json!({"large": "y".repeat(TRANSIT_INLINE_LIMIT)});
    *payload.lock().unwrap() = serde_json::to_vec(&value).unwrap();
    let transit = runtime.transit().unwrap();
    let reference = transit
        .emit(&runtime, value.clone().into(), &Address::user("@ext_peer:/root/work", "consume"), &CallScope::default())
        .unwrap();
    assert_eq!(reference["context"], "/root/work");
    assert_eq!(reference["owner"], "@ext_peer:/root/work");
    assert_eq!(reference["size"], payload.lock().unwrap().len());
    assert!(is_transit_ref(&reference));
    assert_eq!(transit.resolve(&runtime, &reference, &CallScope::default()).unwrap(), TransitValue::Json(value));
    assert_eq!(*calls.lock().unwrap(), ["matter.create", "matter.write", "matter.read", "matter.delete"]);
}

#[test]
fn an_object_is_taken_once_and_only_by_its_wrapper() {
    let (runtime, _) = runtime_with(&[("", "consume")]);
    let transit = runtime.transit().unwrap();
    let reference =
        transit.emit(&runtime, json!({"large": true}).into(), &Address::user("/root", "consume"), &CallScope::default()).unwrap();
    assert_eq!(ref_kind(&reference), Some("object"));
    assert_eq!(transit.resolve(&runtime, &reference, &CallScope::default()).unwrap(), TransitValue::Json(json!({"large": true})));
    assert!(transit.resolve(&runtime, &reference, &CallScope::default()).is_err(), "a second take fails");
    let foreign = json!({"@object": "obj_x", "wrapper": "other", "type": ""});
    assert!(transit.resolve(&runtime, &foreign, &CallScope::default()).is_err());
}

#[test]
fn a_file_is_deleted_once_decoded_and_text_bytes_keep_their_format() {
    let (runtime, _) = runtime_with(&[]);
    let transit = runtime.transit().unwrap();
    let target = Address::user("child", "consume");
    let value = json!({"payload": "z".repeat(TRANSIT_INLINE_LIMIT + 1)});
    let reference = transit.emit(&runtime, value.clone().into(), &target, &CallScope::default()).unwrap();
    let path = reference["@file"].as_str().unwrap().to_string();
    assert_eq!(transit.resolve(&runtime, &reference, &CallScope::default()).unwrap(), TransitValue::Json(value));
    assert!(!std::path::Path::new(&path).exists(), "the transit file remains");

    let text = "x".repeat(TRANSIT_INLINE_LIMIT + 1);
    let reference = transit.emit(&runtime, json!(text).into(), &target, &CallScope::default()).unwrap();
    assert_eq!(reference["format"], "text");
    assert_eq!(transit.resolve(&runtime, &reference, &CallScope::default()).unwrap(), TransitValue::Json(json!(text)));

    let bytes = vec![0u8, 255, 7];
    let reference = transit.emit(&runtime, bytes.clone().into(), &target, &CallScope::default()).unwrap();
    assert_eq!(reference["format"], "bytes", "bytes never travel inline");
    let received = params(&runtime, json!({"blob": reference}));
    assert_eq!(received.bytes("blob").unwrap(), bytes);
    assert_eq!(received.value("blob").unwrap_err().downcast_ref::<TransitError>().unwrap().reason, "type_mismatch");
}

#[test]
fn small_values_and_business_data_stay_as_they_are() {
    let (runtime, _) = runtime_with(&[]);
    let transit = runtime.transit().unwrap();
    let target = Address::user("child", "consume");
    for value in [json!(null), json!(true), json!(3), json!("short"), json!({"k": "v"}), json!([1, 2])] {
        assert_eq!(transit.emit(&runtime, value.clone().into(), &target, &CallScope::default()).unwrap(), value);
    }
    let sibling = json!({"@matter": "state", "context": "/root", "consume": true, "format": "json", "revision": 1, "size": 2, "business": true});
    assert!(!is_transit_ref(&sibling), "an object with business fields is not a transit reference");
    assert_eq!(transit.resolve(&runtime, &sibling, &CallScope::default()).unwrap(), TransitValue::Json(sibling));
}

#[test]
fn a_file_outside_the_context_tree_or_a_link_is_refused() {
    let (runtime, root) = runtime_with(&[]);
    let transit = runtime.transit().unwrap();
    let outside = std::env::temp_dir().join(format!("brique-outside-{}.bin", crate::ids::new_id()));
    std::fs::write(&outside, b"1").unwrap();
    let escape = format!("{}/../{}", root.display(), outside.file_name().unwrap().to_string_lossy());
    for path in [outside.display().to_string(), escape] {
        let err = transit.resolve(&runtime, &json!({"@file": path, "format": "json"}), &CallScope::default()).unwrap_err();
        let reason = err.downcast_ref::<TransitError>().map(|transit| transit.reason.as_str());
        assert_eq!(reason, Some("invalid_reference"), "{err}");
    }
    assert!(outside.exists(), "a refused file is not deleted");
    #[cfg(unix)]
    {
        let link = root.join("link.bin");
        std::os::unix::fs::symlink(&outside, &link).unwrap();
        let err =
            transit.resolve(&runtime, &json!({"@file": link.display().to_string(), "format": "json"}), &CallScope::default());
        assert!(err.is_err() && outside.exists(), "a symbolic link is refused");
    }
    let _ = std::fs::remove_file(outside);
}

#[test]
fn unconsumed_references_are_released_with_the_params() {
    let (runtime, _) = runtime_with(&[]);
    let transit = runtime.transit().unwrap();
    let file = transit.write_file(b"\"unread\"".to_vec(), "json").unwrap();
    transit.post_object("obj_unread", TransitValue::Json(json!(1)));
    drop(params(&runtime, json!({"a": file, "b": [{"@object": "obj_unread", "wrapper": "test", "type": ""}], "c": "plain"})));
    assert_eq!((files_left(&runtime), transit.objects_left()), (0, 0));
}

#[test]
fn incoming_matters_are_references_never_read() {
    let (runtime, _) = runtime_with(&[]);
    let incoming =
        crate::router::incoming_matter_params(&[json!({"context": "/root/a", "id": "one", "repr": "doc", "mode": "read"})]);
    let params = params(
        &runtime,
        json!({"@matter": incoming, "result": {"context": "/root/b", "id": "two"}, "data": {"context": "/x", "id": "y", "extra": 1}}),
    );
    assert_eq!(params.matter("doc").unwrap(), MatterRef::new("/root/a", "one").with_mode("read"));
    assert_eq!(params.value("doc").unwrap(), json!({"context": "/root/a", "id": "one", "mode": "read"}));
    assert_eq!(params.matter("result").unwrap(), MatterRef::new("/root/b", "two"), "a result field in the wire form");
    assert_eq!(params.matter("data").unwrap_err().downcast_ref::<TransitError>().unwrap().reason, "type_mismatch");
    assert_eq!(params.matter("none").unwrap_err().downcast_ref::<TransitError>().unwrap().reason, "not_found");
    assert_eq!(serde_json::to_value(MatterRef::new("/c", "i")).unwrap(), json!({"context": "/c", "id": "i"}));
    assert!(matter_entries("p", &[MatterRef::new(" ", "i")]).is_err(), "an incomplete reference is refused");
    let _ = TYPE_USER;
}
