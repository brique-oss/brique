/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The Matter client (Wrapper.md §14.1.5) and the shared corpus vectors/matter_client.json.

use std::collections::VecDeque;
use std::sync::{Arc, Mutex};
use std::time::Duration;

use serde_json::{json, Map, Value};

use super::transit::{params, runtime_with};
use super::vector;
use crate::http::{HttpStatus, LeaseHttp};
use crate::matter_client::{
    classify_substance, dump_lines, guarded_write_pause, parse_lines, revision_of, write_params, Substance,
};
use crate::{is_line_count_mismatch, CallError, Error, MatterClient, Runtime, INLINE_APPEND_MAX};

fn cause(err: &Error) -> String {
    err.downcast_ref::<CallError>().map(|e| e.details["cause"].as_str().unwrap_or("").to_string()).unwrap_or_default()
}

#[test]
fn matter_client_vectors() {
    let corpus = vector("matter_client.json");
    for case in corpus["substance"].as_array().unwrap() {
        let name = case["name"].as_str().unwrap();
        match (classify_substance(&case["data"]), case.get("error")) {
            (Err(err), Some(want)) => assert_eq!(cause(&err), want.as_str().unwrap(), "{name}"),
            (Ok(Substance::Inline(text)), None) => {
                assert_eq!(
                    (case["result"]["kind"].as_str(), Some(text.as_str())),
                    (Some("inline"), case["result"]["text"].as_str()),
                    "{name}"
                )
            }
            (Ok(Substance::Lease(url)), None) => {
                assert_eq!(
                    (case["result"]["kind"].as_str(), Some(url.as_str())),
                    (Some("lease"), case["result"]["url"].as_str()),
                    "{name}"
                )
            }
            (got, want) => panic!("{name}: got {got:?}, want error {want:?}"),
        }
    }
    for case in corpus["revision"].as_array().unwrap() {
        assert_eq!(revision_of(&case["brique"]), case["revision"].as_i64().unwrap(), "{case}");
    }
    for case in corpus["lines"].as_array().unwrap() {
        let name = case["name"].as_str().unwrap();
        match (parse_lines(&case["text"]), case.get("error")) {
            (Err(err), Some(want)) => assert_eq!(cause(&err), want.as_str().unwrap(), "{name}"),
            (Ok(lines), None) => assert_eq!(json!(lines), case["lines"], "{name}"),
            (got, want) => panic!("{name}: got {got:?}, want error {want:?}"),
        }
    }
    for case in corpus["dump_lines"].as_array().unwrap() {
        let lines: Vec<Map<String, Value>> = serde_json::from_value(case["lines"].clone()).unwrap();
        assert_eq!(dump_lines(&lines).unwrap(), case["text"].as_str().unwrap(), "{}", case["name"]);
    }
    assert_eq!(INLINE_APPEND_MAX as u64, corpus["append"]["inline_max_bytes"].as_u64().unwrap());
    let pause = &corpus["guarded_write_pause"];
    let (base, cap) = (pause["base_ms"].as_i64().unwrap(), pause["cap_ms"].as_i64().unwrap());
    for case in pause["cases"].as_array().unwrap() {
        let attempt = case["attempt"].as_u64().unwrap() as u32;
        let high = guarded_write_pause(attempt, 1.0, base, cap).as_secs_f64() * 1000.0;
        assert!((high - case["max_ms"].as_f64().unwrap()).abs() < 1e-6, "attempt {attempt}: up to {high} ms");
        assert_eq!(guarded_write_pause(attempt, 0.0, base, cap), Duration::ZERO);
    }
    for case in corpus["write_params"].as_array().unwrap() {
        let params = write_params("m", "{}", case["expected_revision"].as_i64());
        assert_eq!(params.get("expected_revision").cloned().unwrap_or(Value::Null), case["param"], "{case}");
    }
}

/// The lease answers of the tests, in order: Ok(body) or Err(status).
struct ScriptedHttp {
    answers: Mutex<VecDeque<Result<Vec<u8>, u16>>>,
    uploaded: Mutex<Vec<String>>,
}

impl ScriptedHttp {
    fn next(&self) -> Result<Vec<u8>, Error> {
        match self.answers.lock().unwrap().pop_front().expect("an HTTP answer") {
            Ok(body) => Ok(body),
            Err(status) => Err(Box::new(HttpStatus { status, what: "test" })),
        }
    }
}

impl LeaseHttp for ScriptedHttp {
    fn put(&self, _url: &str, data: &[u8], _timeout: Duration) -> Result<Map<String, Value>, Error> {
        self.uploaded.lock().unwrap().push(String::from_utf8(data.to_vec()).unwrap());
        self.next().map(|_| Map::new())
    }
    fn get(&self, _url: &str, _limit: usize, _timeout: Duration) -> Result<Vec<u8>, Error> {
        self.next()
    }
}

type Calls = Arc<Mutex<Vec<(String, String, Map<String, Value>)>>>;
/// The answers of the engine of Matters, by capacity, in order.
type Answers = Arc<Mutex<VecDeque<(String, Result<Value, Value>)>>>;

/// A client whose engine answers from `answers` (by capacity, in order) and whose leases answer from `http`.
fn client(
    answers: Vec<(&str, Result<Value, Value>)>,
    http: Vec<Result<Vec<u8>, u16>>,
) -> (MatterClient, Calls, Arc<ScriptedHttp>, Runtime) {
    let (runtime, _) = runtime_with(&[]);
    let transit = runtime.transit().unwrap();
    let scripted = Arc::new(ScriptedHttp { answers: Mutex::new(http.into()), uploaded: Mutex::new(Vec::new()) });
    transit.set_http(scripted.clone());
    let queue: Answers = Arc::new(Mutex::new(answers.into_iter().map(|(cap, answer)| (cap.to_string(), answer)).collect()));
    let calls: Calls = Arc::new(Mutex::new(Vec::new()));
    let recorded = calls.clone();
    transit.set_matter_invoke(Arc::new(move |context: &str, cap: &str, params: Map<String, Value>| {
        recorded.lock().unwrap().push((context.to_string(), cap.to_string(), params));
        let (want, answer) = queue.lock().unwrap().pop_front().unwrap_or_else(|| panic!("unexpected {cap}"));
        assert_eq!(want, cap);
        match answer {
            Ok(payload) => Ok(payload.as_object().unwrap().clone()),
            Err(error) => Err(Box::new(CallError::from_value(&error))),
        }
    }));
    let store = params(&runtime, json!({})).store("/root/notes");
    (store, calls, scripted, runtime)
}

fn inline(text: &str) -> Value {
    json!({"kind": "inline", "bytes": text})
}

fn lease() -> Value {
    json!({"kind": "http", "http": {"base_url": "http://h", "path": "/s", "tok": "t"}})
}

#[test]
fn read_inline_and_through_a_stale_lease() {
    let (store, calls, _, _) = client(
        vec![
            (
                "matter.read",
                Ok(json!({"data": inline(r#"{"a":1}"#), "brique": {"revision": "1790000000000000001"}, "functional": {"x": 1}})),
            ),
            ("matter.read", Ok(json!({"data": lease(), "brique": {"revision": 3}}))),
            ("matter.read", Ok(json!({"data": lease(), "brique": {"revision": 4}}))),
        ],
        vec![Err(409), Ok(br#"{"b":2}"#.to_vec())],
    );
    let view = store.read("m").unwrap();
    assert_eq!(
        (view.content, view.revision, view.descriptor),
        (json!({"a": 1}).as_object().unwrap().clone(), 1_790_000_000_000_000_001, json!({"x": 1}).as_object().unwrap().clone())
    );
    let view = store.read("m").unwrap();
    assert_eq!((json!(view.content), view.revision), (json!({"b": 2}), 4), "a stale lease is read again");
    let calls = calls.lock().unwrap();
    assert!(calls.iter().all(|(context, cap, _)| context == "/root/notes" && cap == "matter.read"));
    assert_eq!(calls[0].2["read_mode"], "functional|data|brique");
}

#[test]
fn a_write_is_guarded_by_a_decimal_revision_and_a_refused_lease_is_a_consistency_failure() {
    let (store, calls, _, _) =
        client(vec![("matter.write", Ok(json!({"revision": 9}))), ("matter.read", Ok(json!({"data": lease()})))], vec![Err(403)]);
    let content = json!({"b": 1, "a": "<&>"}).as_object().unwrap().clone();
    assert_eq!(store.write("m", &content, Some(1_790_000_000_000_000_001)).unwrap(), 9);
    let params = calls.lock().unwrap()[0].2.clone();
    assert_eq!(params["expected_revision"], "1790000000000000001");
    assert_eq!(params["data"], "{\n  \"b\": 1,\n  \"a\": \"<&>\"\n}", "keys keep their order");
    let err = store.read_text("m").unwrap_err();
    assert_eq!(
        (cause(&err), err.downcast_ref::<CallError>().unwrap().details["status"].clone()),
        ("lease_refused".into(), json!(403))
    );
}

#[test]
fn appends_go_inline_or_through_the_lease() {
    let big = "y".repeat(INLINE_APPEND_MAX);
    let (store, calls, http, _) = client(
        vec![
            ("matter.append", Ok(json!({"total_lines": 7}))),
            ("matter.append", Ok(json!({"http_data": {"base_url": "http://h", "path": "/a", "tok": "t"}}))),
            ("matter.append", Ok(json!({"http_data": {"base_url": "http://h", "path": "/a", "tok": "t"}}))),
        ],
        vec![Ok(Vec::new()), Err(409)],
    );
    let line = |text: &str| json!({"t": text}).as_object().unwrap().clone();
    assert_eq!(store.append_lines("j", &[line("a"), line("b")], 5).unwrap(), 7);
    assert_eq!(calls.lock().unwrap()[0].2["data"], "{\"t\":\"a\"}\n{\"t\":\"b\"}\n");
    assert_eq!(store.append_lines("j", &[line(&big)], 7).unwrap(), 8);
    assert_eq!(calls.lock().unwrap()[1].2["http_data"], true);
    assert_eq!(http.uploaded.lock().unwrap()[0], format!("{{\"t\":\"{big}\"}}\n"));
    let err = store.append_lines("j", &[line(&big)], 8).unwrap_err();
    assert!(is_line_count_mismatch(err.as_ref()), "a lease refused 409 is a line count mismatch: {err}");
}

#[test]
fn an_update_starts_again_after_a_lost_race_and_gives_up_at_last() {
    let mismatch = json!({"code": "refused", "message": "moved on", "details": {"reason": "revision_mismatch"}});
    let read = |count: i64, revision: i64| {
        ("matter.read", Ok(json!({"data": inline(&format!("{{\"count\":{count}}}")), "brique": {"revision": revision}})))
    };
    let (store, calls, _, _) = client(
        vec![read(1, 10), ("matter.write", Err(mismatch.clone())), read(2, 11), ("matter.write", Ok(json!({"revision": 12})))],
        vec![],
    );
    let result = store
        .update("c", |content| {
            let count = content["count"].as_i64().unwrap();
            Ok((Some(json!({"count": count + 1}).as_object().unwrap().clone()), count + 1))
        })
        .unwrap();
    assert_eq!(result, 3);
    assert_eq!(calls.lock().unwrap()[3].2["expected_revision"], "11", "the second write is guarded by the revision read again");

    let (store, _, _, _) = client(vec![read(1, 10)], vec![]);
    assert_eq!(store.update("c", |_| Ok((None, "nothing to write"))).unwrap(), "nothing to write");

    let attempts = crate::settings::setting_int("BRIQUE_CAS_ATTEMPTS") as usize;
    let mut answers = Vec::new();
    for _ in 0..attempts {
        answers.push(read(1, 10));
        answers.push(("matter.write", Err(mismatch.clone())));
    }
    let (store, _, _, _) = client(answers, vec![]);
    let err = store.update("c", |_| Ok((Some(Map::new()), ()))).unwrap_err();
    assert!(crate::is_concurrency_exhausted(err.as_ref()), "{err}");
    let failure = err.downcast_ref::<CallError>().expect("a typed error");
    assert_eq!(failure.message, format!("revision conflicts on c exhausted {attempts} attempts"));
    assert_eq!((failure.details["what"].clone(), failure.details["attempts"].clone()), (json!("c"), json!(attempts)));
}

#[test]
fn lines_stat_exists_objective_create_and_batches() {
    let (store, calls, _, _) = client(
        vec![
            (
                "matter.read",
                Ok(
                    json!({"data": {"kind": "inline", "bytes": "{\"a\":1}\n{\"a\":2}\n", "total_lines": 9}, "brique": {"revision": 5}}),
                ),
            ),
            ("matter.stat", Ok(json!({"revision": 5, "total_lines": 9}))),
            ("matter.exists", Ok(json!({"exist": true}))),
            ("matter.read", Ok(json!({"meaning": {"objective": {"name": "notes"}}}))),
            ("matter.create", Ok(json!({"revision": 1}))),
            (
                "matter.read_batch",
                Ok(
                    json!({"result": [{"ok": true, "data": inline("{\"n\":1}")}, {"ok": false, "error": {"code": "not_found", "message": "gone"}}]}),
                ),
            ),
        ],
        vec![],
    );
    let lines = store.read_lines("j", 7, 2).unwrap();
    assert_eq!((json!(lines.lines), lines.total_lines, lines.revision, lines.offset), (json!([{"a": 1}, {"a": 2}]), 9, 5, 7));
    assert_eq!(calls.lock().unwrap()[0].2["data_range"], json!({"unit": "lines", "offset": 7, "length": 2}));
    assert_eq!(store.stat("j").unwrap(), (5, 9));
    assert!(store.exists("j").unwrap());
    assert_eq!(json!(store.objective("j").unwrap()), json!({"name": "notes"}));
    assert_eq!(store.create("k", json!({"brique": {}}), Some(json!({"n": 0}).as_object().unwrap())).unwrap(), 1);
    assert_eq!(calls.lock().unwrap()[4].2["payload"], "{\n  \"n\": 0\n}");
    let err = store.read_many(&["a", "b"]).unwrap_err();
    assert!(crate::is_not_found(err.as_ref()), "{err}");
    assert_eq!(store.in_context("/root/other").context(), "/root/other");
}
