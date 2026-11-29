/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::time::Duration;

use brique_wrapper::{json, Error, HandlerResult, Map, Params, Value};

use crate::infer_anthropic::{output_format_of, request_of};
use crate::infer_openai::{copy_parameter, execute_bearer, json_content, plain_messages};
use crate::native_tools::refuse_native_tools;
use crate::py::{dict, dict_or_empty, failure, or, str_of, truthy};
use crate::retry::Https;

pub const API_URL: &str = "https://api.mistral.ai/v1/chat/completions";

/// The body of the chat-completions APIs (Mistral, Scaleway), which take the same options.
pub fn chat_body(request: &Value, provider: &str, adapter: &str) -> Result<Value, Error> {
    refuse_native_tools(request, provider)?;
    let request = dict(request)?;
    let parameters = dict_or_empty(request.get("parameters"))?;
    let requirements = dict_or_empty(request.get("requirements"))?;
    let output = dict_or_empty(request.get("output"))?;
    let mut body = Map::new();
    body.insert("model".into(), request.get("model").cloned().unwrap_or(Value::Null));
    body.insert("messages".into(), Value::Array(plain_messages(request)?));
    copy_parameter(&parameters, &mut body, "max_output_tokens", "max_tokens");
    copy_parameter(&parameters, &mut body, "temperature", "temperature");
    copy_parameter(&parameters, &mut body, "top_p", "top_p");
    copy_parameter(&parameters, &mut body, "stop", "stop");
    if truthy(requirements.get("reasoning")) {
        body.insert("reasoning_effort".into(), requirements["reasoning"].clone());
    }
    let output_format = or(output.get("format"), &json!("text")).clone();
    match output_format.as_str() {
        Some("text") => {}
        Some("json") => {
            body.insert("response_format".into(), json!({"type": "json_object"}));
        }
        Some("json_schema") => {
            body.insert(
                "response_format".into(),
                json!({"type": "json_schema", "json_schema": {"name": "brique_response", "schema": output.get("schema").cloned().unwrap_or(Value::Null)}}),
            );
        }
        _ => return Err(failure(format!("unsupported output.format for {adapter} adapter: {}", str_of(&output_format)))),
    }
    Ok(Value::Object(body))
}

pub fn adapt_request(request: &Value) -> Result<Value, Error> {
    chat_body(request, "mistral", "Mistral")
}

/// The answer of a chat-completions API, from the raw content of its first choice.
pub fn chat_answer(
    provider_response: &Value,
    raw: Value,
    duration_ms: i64,
    output_format: &str,
    provider: &str,
) -> Result<Value, Error> {
    let response = dict(provider_response)?;
    let content = match (&raw, output_format) {
        (Value::String(text), "json" | "json_schema") => json_content(text)?,
        (_, "json" | "json_schema") => return Err(failure("the answer of the provider is not text")),
        (_, _) => raw.clone(),
    };
    let choice = first_choice(response)?;
    let usage = dict_or_empty(response.get("usage"))?;
    let take = |key: &str| usage.get(key).cloned().unwrap_or(Value::Null);
    Ok(json!({
        "output": {"format": output_format, "content": content},
        "resolved": {"provider": provider, "model": response.get("model").cloned().unwrap_or(Value::Null)},
        "usage": {"input_tokens": take("prompt_tokens"), "output_tokens": take("completion_tokens"), "total_tokens": take("total_tokens")},
        "finish_reason": choice.get("finish_reason").cloned().unwrap_or(Value::Null),
        "duration_ms": duration_ms,
    }))
}

/// `(choices or [{}])[0]`.
pub fn first_choice(response: &Map<String, Value>) -> Result<Map<String, Value>, Error> {
    match response.get("choices") {
        Some(Value::Array(items)) if !items.is_empty() => dict(&items[0]).cloned(),
        Some(other) if truthy(Some(other)) => Err(failure("choices is not a list")),
        _ => Ok(Map::new()),
    }
}

pub fn normalize_response(provider_response: &Value, duration_ms: i64, output_format: &str) -> Result<Value, Error> {
    let choice = first_choice(dict(provider_response)?)?;
    let message = dict_or_empty(choice.get("message"))?;
    let raw = match message.get("content") {
        Some(Value::Array(chunks)) => {
            json!(chunks
                .iter()
                .filter(|c| c.is_object())
                .map(|c| c.get("text").and_then(Value::as_str).unwrap_or(""))
                .collect::<String>())
        }
        other => or(other, &json!("")).clone(),
    };
    chat_answer(provider_response, raw, duration_ms, output_format, "mistral")
}

// <brique:capacity name="infer.mistral">
pub fn infer_mistral(params: &Params) -> HandlerResult {
    // a model call lasts seconds to minutes: acknowledge at once (`running`), then heartbeat until the answer
    let _alive = params.keepalive();
    let request = request_of(params)?;
    let output_format = output_format_of(&request)?;
    let provider_request = adapt_request(&request)?;
    let (provider_response, duration_ms) =
        execute_bearer(&Https { timeout: Duration::from_secs(120) }, API_URL, "MISTRAL_API_KEY", "Mistral", &provider_request)?;
    Ok(json!({"response": normalize_response(&provider_response, duration_ms, &output_format)?}))
}
// </brique:capacity>
