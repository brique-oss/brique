/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::time::{Duration, Instant};

use brique_wrapper::{json, Error, HandlerResult, Map, Params, Value};

use crate::infer_anthropic::{output_format_of, request_of};
use crate::native_tools::refuse_native_tools;
use crate::py::{dict, dict_or_empty, failure, json_loads, or, str_of, truthy};
use crate::retry::{post_with_retry, sleep_s, Https, Poster, ATTEMPTS};

pub const API_URL: &str = "https://api.openai.com/v1/responses";

/// The role and content of each canonical message, as the chat APIs take them.
pub fn plain_messages(request: &Map<String, Value>) -> Result<Vec<Value>, Error> {
    match request.get("messages") {
        None => Ok(Vec::new()),
        Some(Value::Array(items)) => items
            .iter()
            .map(|m| {
                let m = dict(m)?;
                Ok(json!({"role": m.get("role").cloned().unwrap_or(Value::Null), "content": m.get("content").cloned().unwrap_or(Value::Null)}))
            })
            .collect(),
        Some(_) => Err(failure("request.messages is not a list")),
    }
}

/// Copies `parameters[from]` to `body[to]` when it is present and not null.
pub fn copy_parameter(parameters: &Map<String, Value>, body: &mut Map<String, Value>, from: &str, to: &str) {
    if let Some(value) = parameters.get(from).filter(|v| !v.is_null()) {
        body.insert(to.into(), value.clone());
    }
}

pub fn adapt_request(request: &Value) -> Result<Value, Error> {
    refuse_native_tools(request, "openai")?;
    let request = dict(request)?;
    let parameters = dict_or_empty(request.get("parameters"))?;
    let requirements = dict_or_empty(request.get("requirements"))?;
    let output = dict_or_empty(request.get("output"))?;
    let mut body = Map::new();
    body.insert("model".into(), request.get("model").cloned().unwrap_or(Value::Null));
    body.insert("input".into(), Value::Array(plain_messages(request)?));
    copy_parameter(&parameters, &mut body, "temperature", "temperature");
    copy_parameter(&parameters, &mut body, "top_p", "top_p");
    copy_parameter(&parameters, &mut body, "max_output_tokens", "max_output_tokens");
    if parameters.get("stop").is_some_and(|v| !v.is_null()) {
        return Err(failure(
            "request.parameters.stop has no direct mapping in the OpenAI Responses API contract used by this capacity",
        ));
    }
    if truthy(requirements.get("reasoning")) {
        body.insert("reasoning".into(), json!({"effort": requirements["reasoning"]}));
    }
    let output_format = or(output.get("format"), &json!("text")).clone();
    let text = match output_format.as_str() {
        Some("text") => json!({"format": {"type": "text"}}),
        Some("json") => json!({"format": {"type": "json_object"}}),
        Some("json_schema") => json!({"format": {"type": "json_schema", "name": "brique_response",
                                                  "schema": output.get("schema").cloned().unwrap_or(Value::Null), "strict": true}}),
        _ => return Err(failure(format!("unsupported output.format for OpenAI adapter: {}", str_of(&output_format)))),
    };
    body.insert("text".into(), text);
    Ok(Value::Object(body))
}

/// Posts with a bearer key read from the environment, and returns the answer as JSON with the duration of the call.
pub fn execute_bearer(
    poster: &dyn Poster,
    url: &str,
    key_env: &str,
    name: &str,
    provider_request: &Value,
) -> Result<(Value, i64), Error> {
    let api_key =
        std::env::var(key_env).ok().filter(|k| !k.is_empty()).ok_or_else(|| failure(format!("{key_env} is unavailable")))?;
    let headers = [("Authorization", format!("Bearer {api_key}")), ("Content-Type", "application/json".to_string())];
    let start = Instant::now();
    let answer = post_with_retry(poster, url, &headers, provider_request, ATTEMPTS, &mut sleep_s)?;
    let duration_ms = start.elapsed().as_millis() as i64;
    if answer.status >= 400 {
        return Err(failure(format!("{name} request failed ({}): {}", answer.status, answer.body)));
    }
    Ok((json_loads(&answer.body)?, duration_ms))
}

/// The JSON content of an answer asked as JSON: nothing when the answer is empty.
pub fn json_content(raw_text: &str) -> Result<Value, Error> {
    if raw_text.is_empty() {
        Ok(Value::Null)
    } else {
        json_loads(raw_text)
    }
}

pub fn normalize_response(provider_response: &Value, duration_ms: i64, output_format: &str) -> Result<Value, Error> {
    let response = dict(provider_response)?;
    let status = response.get("status").cloned().unwrap_or(Value::Null);
    if matches!(status.as_str(), Some("failed" | "cancelled")) {
        return Err(failure(format!("OpenAI inference ended with status '{}'", str_of(&status))));
    }
    let mut raw_text = String::new();
    for item in response.get("output").and_then(Value::as_array).into_iter().flatten() {
        for block in item.get("content").and_then(Value::as_array).into_iter().flatten() {
            if block.get("type").and_then(Value::as_str) == Some("output_text") {
                raw_text.push_str(block.get("text").and_then(Value::as_str).unwrap_or(""));
            }
        }
    }
    let content = if matches!(output_format, "json" | "json_schema") { json_content(&raw_text)? } else { json!(raw_text) };
    let finish_reason = match status.as_str() {
        Some("completed") => json!("stop"),
        Some("incomplete") => dict_or_empty(response.get("incomplete_details"))?.get("reason").cloned().unwrap_or(Value::Null),
        _ => status.clone(),
    };
    let usage = dict_or_empty(response.get("usage"))?;
    let take = |key: &str| usage.get(key).cloned().unwrap_or(Value::Null);
    Ok(json!({
        "output": {"format": output_format, "content": content},
        "resolved": {"provider": "openai", "model": response.get("model").cloned().unwrap_or(Value::Null)},
        "usage": {"input_tokens": take("input_tokens"), "output_tokens": take("output_tokens"), "total_tokens": take("total_tokens")},
        "finish_reason": finish_reason,
        "duration_ms": duration_ms,
    }))
}

// <brique:capacity name="infer.openai">
pub fn infer_openai(params: &Params) -> HandlerResult {
    // a model call lasts seconds to minutes: acknowledge at once (`running`), then heartbeat until the answer
    let _alive = params.keepalive();
    let request = request_of(params)?;
    let output_format = output_format_of(&request)?;
    let provider_request = adapt_request(&request)?;
    let (provider_response, duration_ms) =
        execute_bearer(&Https { timeout: Duration::from_secs(120) }, API_URL, "OPENAI_API_KEY", "OpenAI", &provider_request)?;
    Ok(json!({"response": normalize_response(&provider_response, duration_ms, &output_format)?}))
}
// </brique:capacity>
