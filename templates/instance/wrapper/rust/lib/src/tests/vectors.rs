/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The shared corpora of vectors/: this runtime must agree with the engine and with the Python, Go and C++ runtimes.

use std::collections::HashMap;

use serde_json::{json, Map, Value};

use super::vector;
use crate::busy::{busy_pause_with, is_busy_response};
use crate::settings::{declared, read_setting_with};
use crate::{frame, CallError, Intention, Response, Runtime, RuntimeConfig};

#[test]
fn wrapper_frames() {
    let corpus = vector("wrapper_frames.json");
    let cases = corpus["cases"].as_array().expect("cases");
    assert!(!cases.is_empty());
    for case in cases {
        let name = case["name"].as_str().unwrap();
        let decoded = frame::decode(case["raw"].as_str().unwrap());
        assert_eq!(decoded.is_ok(), case["accept"].as_bool().unwrap(), "{name}: {decoded:?}");
        if let Ok((envelope, delegation)) = decoded {
            assert_eq!(envelope.kind, case["message_kind"].as_str().unwrap(), "{name}");
            assert_eq!(delegation, case["delegation"].as_str().unwrap(), "{name}");
        }
    }
}

#[test]
fn typed_errors() {
    let corpus = vector("errors.json");
    for case in corpus["cases"].as_array().unwrap() {
        let failure = CallError::from_value(&case["error"]);
        assert_eq!(failure.kind().as_str(), case["kind"].as_str().unwrap(), "{case}");
        assert_eq!(failure.outcome_unknown(), case["outcome_unknown"].as_bool().unwrap(), "{case}");
    }
    let defaults = CallError::from_value(&Value::Null);
    assert_eq!(defaults.code, corpus["defaults"]["code"].as_str().unwrap());
    assert_eq!(defaults.message, corpus["defaults"]["message"].as_str().unwrap());
}

#[test]
fn busy_retry() {
    let corpus = vector("busy_retry.json");
    for case in corpus["is_busy"].as_array().unwrap() {
        let response: Response = serde_json::from_value(case["response"].clone()).unwrap();
        assert_eq!(is_busy_response(&response), case["busy"].as_bool().unwrap(), "{}", case["name"]);
    }
    let defaults = &corpus["defaults"];
    let (base, cap) = (defaults["base_ms"].as_i64().unwrap(), defaults["cap_ms"].as_i64().unwrap());
    for case in corpus["pause"].as_array().unwrap() {
        let attempt = case["attempt"].as_u64().unwrap() as u32;
        let (min, max) = (case["min_ms"].as_f64().unwrap(), case["max_ms"].as_f64().unwrap());
        for random in [0.0, 0.25, 0.5, 0.999_999] {
            let pause = busy_pause_with(attempt, random, base, cap).as_secs_f64() * 1000.0;
            assert!(pause >= min - 1e-6 && pause <= max + 1e-6, "attempt {attempt} random {random}: {pause} ms");
        }
    }
    let attempts = declared().into_iter().find(|setting| setting.name == "BRIQUE_BUSY_ATTEMPTS").unwrap();
    assert_eq!(attempts.default, defaults["attempts"].as_i64().unwrap());
    for case in corpus["settings"].as_array().unwrap() {
        let env: HashMap<String, String> =
            case["env"].as_object().unwrap().iter().map(|(k, v)| (k.clone(), v.as_str().unwrap().to_string())).collect();
        let (value, _, _) = read_setting_with(&attempts, &|name| env.get(name).cloned());
        assert_eq!(value, case["attempts"].as_i64().unwrap(), "{case}");
    }
}

#[test]
fn settings_are_the_shared_declarations() {
    let corpus = vector("settings.json");
    let shared = corpus["settings"].as_array().unwrap();
    let declared = declared();
    assert!(declared.len() >= shared.len());
    for (index, want) in shared.iter().enumerate() {
        let got = &declared[index];
        assert_eq!(got.name, want["name"].as_str().unwrap(), "setting {index}");
        assert_eq!(got.default, want["default"].as_i64().unwrap(), "{}", got.name);
        assert_eq!(got.minimum, want["minimum"].as_i64().unwrap(), "{}", got.name);
        assert_eq!(got.strict, want["policy"] == "strict", "{}", got.name);
        assert!(!want["what"].as_str().unwrap().is_empty() && !want["unit"].as_str().unwrap().is_empty());
    }
}

#[test]
fn settings_values_and_sources() {
    let busy = declared().into_iter().find(|setting| setting.name == "BRIQUE_BUSY_ATTEMPTS").unwrap();
    for bad in ["abc", "1.5", "-3", "0"] {
        assert_eq!(read_setting_with(&busy, &|_| Some(bad.into())), (8, "ignored", None), "{bad}");
    }
    assert_eq!(read_setting_with(&busy, &|_| Some(" 3 ".into())), (3, "env", None));
    assert_eq!(read_setting_with(&busy, &|_| None), (8, "default", None));
    let base = declared().into_iter().find(|setting| setting.name == "BRIQUE_BUSY_BASE_MS").unwrap();
    assert_eq!(read_setting_with(&base, &|_| Some("0".into())).0, 0, "zero is allowed for this one");
    let concurrency = declared().into_iter().find(|setting| setting.name == "BRIQUE_MAX_CONCURRENCY").unwrap();
    for bad in ["abc", "0", "-1"] {
        assert!(read_setting_with(&concurrency, &|_| Some(bad.into())).2.is_some(), "strict setting with {bad} must fail");
    }
}

/// An empty identity or payload may be absent from the wire: the comparison drops them on both sides, and the ts.
fn comparable(mut value: Value) -> Value {
    let object = value.as_object_mut().unwrap();
    for key in ["identity", "payload"] {
        if object.get(key).is_some_and(|field| field.as_object().is_some_and(Map::is_empty)) {
            object.remove(key);
        }
    }
    object.remove("ts");
    value
}

#[test]
fn running_response() {
    let corpus = vector("running_response.json");
    let handle = "Qm9ndXNIYW5kbGVGb3JWZWN0b3JzMDEyMzQ1Njc4OTA";
    for case in corpus["cases"].as_array().unwrap() {
        let runtime = Runtime::with_config(RuntimeConfig {
            wrapper_name: case["wrapper_name"].as_str().unwrap().into(),
            ..RuntimeConfig::default()
        });
        let intention: Intention = serde_json::from_value(case["intention"].clone()).unwrap();
        let delegation = if case["delegated"].as_bool().unwrap() { handle } else { "" };
        let got = serde_json::to_value(crate::router::running_response(&runtime, &intention, delegation)).unwrap();
        assert_eq!(comparable(got), comparable(case["response"].clone()), "{}", case["name"]);
    }
}

#[test]
fn incoming_matters_by_name() {
    let matters = vec![
        json!({"context": " /root/a ", "id": "m1", "repr": "doc"}),
        json!({"context": "/root/a", "id": "m2"}),
        json!({"context": "/root/a", "id": "m3", "repr": "doc", "mode": "read"}),
        json!({"context": "", "id": "ignored"}),
        json!({"context": "/root/a", "id": "bad", "mode": 3}),
        json!("not an object"),
    ];
    let got = crate::router::incoming_matter_params(&matters);
    assert_eq!(
        Value::Object(got),
        json!({
            "doc": [{"context": "/root/a", "id": "m1"}, {"context": "/root/a", "id": "m3", "mode": "read"}],
            "m2": {"context": "/root/a", "id": "m2"},
        })
    );
}

#[test]
fn utc_format() {
    assert_eq!(crate::ids::format_utc(0), "1970-01-01T00:00:00Z");
    assert_eq!(crate::ids::format_utc(1_776_000_000), "2026-04-12T13:20:00Z");
    assert_eq!(crate::ids::format_utc(951_782_400), "2000-02-29T00:00:00Z");
}

#[test]
fn base64_round_trip() {
    for input in [&b""[..], b"f", b"fo", b"foo", b"foob", b"fooba", b"foobar", &[0, 255, 128, 7]] {
        let encoded = crate::ids::base64_encode(input);
        assert_eq!(crate::ids::base64_decode(&encoded).unwrap(), input);
    }
    assert_eq!(crate::ids::base64_encode(b"foobar"), "Zm9vYmFy");
    assert_eq!(crate::ids::base64_encode(b"fo"), "Zm8=");
}

#[test]
fn ids_are_uuid_v4() {
    let id = crate::ids::new_id();
    assert_eq!(id.len(), 36);
    assert_eq!(&id[14..15], "4");
    assert!(matches!(&id[19..20], "8" | "9" | "a" | "b"));
    assert_ne!(id, crate::ids::new_id());
}
