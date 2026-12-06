/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! The shared corpus root/llm/vectors/llm_adapters.json: this implementation answers every case exactly as code/llm_core_python,
//! the key order of an object included.

use std::cell::RefCell;
use std::collections::VecDeque;
use std::path::PathBuf;

use brique_wrapper::{json, CallError, Error, Value};

use crate::retry::{delay_s, post_with_retry, Answer, Poster, Transport, RETRIABLE_STATUS};
use crate::{anthropic_messages, chat_completions, openai_responses, native_tools, tokens_count};

fn corpus() -> Value {
    let path = PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../../vectors/llm_adapters.json");
    serde_json::from_str(&std::fs::read_to_string(&path).unwrap_or_else(|e| panic!("{}: {e}", path.display()))).unwrap()
}

/// The answer of a case in the form the corpus records it.
fn outcome(result: Result<Value, Error>) -> Value {
    match result {
        Ok(value) => json!({"ok": value}),
        Err(err) => match err.downcast_ref::<CallError>() {
            Some(typed) => {
                json!({"error": {"kind": "typed", "code": typed.code, "message": typed.message, "details": typed.details}})
            }
            None => json!({"error": {"kind": "failure", "message": err.to_string()}}),
        },
    }
}

/// Exactly the recorded answer, key order included; the text of a failure only when Python's own text is not recorded as null.
fn agree(name: &str, got: Value, want: &Value) {
    if want["error"]["kind"] == "failure" && got["error"]["kind"] == "failure" && want["error"]["message"].is_null() {
        return;
    }
    let (got_text, want_text) = (serde_json::to_string(&got).unwrap(), serde_json::to_string(want).unwrap());
    assert_eq!(got_text, want_text, "{name}");
}

fn adapter(provider: &str) -> fn(&Value) -> Result<Value, Error> {
    match provider {
        "anthropic" => anthropic_messages::adapt_request,
        "openai" => openai_responses::adapt_request,
        "mistral" => chat_completions::adapt_request,
        "scaleway" => |request| crate::provider_sdk::sdk_body(request, "scaleway", false),
        other => panic!("unknown provider {other}"),
    }
}

#[test]
fn requests_are_adapted_as_in_python() {
    let corpus = corpus();
    let cases = corpus["adapt"].as_array().unwrap();
    assert!(cases.len() > 50);
    for case in cases {
        let got = outcome(adapter(case["provider"].as_str().unwrap())(&case["request"]));
        agree(case["name"].as_str().unwrap(), got, &case["expect"]);
    }
}

#[test]
fn responses_are_normalized_as_in_python() {
    let corpus = corpus();
    for case in corpus["normalize"].as_array().unwrap() {
        let (response, ms, format) = (&case["response"], case["duration_ms"].as_i64().unwrap(), case["format"].as_str().unwrap());
        let result = match case["provider"].as_str().unwrap() {
            "anthropic" => anthropic_messages::normalize_response(response, ms, format, case["native_tools"].as_bool().unwrap()),
            "openai" => openai_responses::normalize_response(response, ms, format),
            provider @ ("mistral" | "scaleway") => chat_completions::normalize_response(response, ms, format, provider),
            other => panic!("unknown provider {other}"),
        };
        agree(case["name"].as_str().unwrap(), outcome(result), &case["expect"]);
    }
}

#[test]
fn token_count_bodies_are_those_of_python() {
    let corpus = corpus();
    for case in corpus["token_count_body"].as_array().unwrap() {
        let result = tokens_count::with_count_defaults(&case["request"])
            .and_then(|request| anthropic_messages::adapt_request(&request))
            .and_then(|body| tokens_count::body_of(&body));
        agree(case["name"].as_str().unwrap(), outcome(result), &case["expect"]);
    }
}

#[test]
fn native_tools_are_detected_as_in_python() {
    let corpus = corpus();
    for case in corpus["uses_native_tools"].as_array().unwrap() {
        assert_eq!(json!(native_tools::uses_native_tools(&case["request"])), case["expect"], "{}", case["name"]);
    }
}

#[test]
fn retries_wait_as_in_python() {
    let corpus = corpus();
    let statuses: Vec<u16> = corpus["retriable_status"].as_array().unwrap().iter().map(|s| s.as_u64().unwrap() as u16).collect();
    let mut ours = RETRIABLE_STATUS.to_vec();
    ours.sort();
    assert_eq!(ours, statuses);
    for case in corpus["retry_delay"].as_array().unwrap() {
        let got = delay_s(case["attempt"].as_u64().unwrap() as u32, case["retry_after"].as_str());
        assert_eq!(json!(got), case["expect"], "{case}");
    }
    for case in corpus["retry"].as_array().unwrap() {
        let provider = Scripted {
            answers: RefCell::new(case["answers"].as_array().unwrap().iter().cloned().collect()),
            retry_after: case["headers"]["retry-after"].as_str().map(str::to_string),
            posts: RefCell::new(0),
        };
        let mut waits = Vec::new();
        let result = post_with_retry(
            &provider,
            "http://provider.test",
            &[],
            &json!({}),
            case["attempts"].as_u64().unwrap() as u32,
            &mut |s| waits.push(s),
        );
        let got = match result {
            Ok(answer) => json!({"status": answer.status, "posts": *provider.posts.borrow(), "waits": waits}),
            Err(_) => json!({"raised": "transport", "posts": *provider.posts.borrow(), "waits": waits}),
        };
        assert_eq!(got, case["expect"], "{}", case["name"]);
    }
}

struct Scripted {
    answers: RefCell<VecDeque<Value>>,
    retry_after: Option<String>,
    posts: RefCell<u32>,
}

impl Poster for Scripted {
    fn post(&self, _url: &str, _headers: &[(&str, String)], _body: &Value) -> Result<Answer, Transport> {
        *self.posts.borrow_mut() += 1;
        match self.answers.borrow_mut().pop_front().expect("an answer") {
            Value::String(_) => Err(Transport("connection failed".into())),
            status => {
                Ok(Answer { status: status.as_u64().unwrap() as u16, retry_after: self.retry_after.clone(), body: String::new() })
            }
        }
    }
}
