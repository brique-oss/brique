/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::time::{Duration, Instant};

use brique_wrapper::{json, Error, HandlerResult, Map, Params, Value};

use crate::native_tools::{check_tool_pairing, uses_native_tools, validate_tools};
use crate::py::{add, dict, dict_or_empty, failure, json_loads, or, or_zero, repr_of, str_of, truthy, typed};
use crate::retry::{post_with_retry, sleep_s, Https, Poster, ATTEMPTS};

pub const API_URL: &str = "https://api.anthropic.com/v1/messages";
pub const ANTHROPIC_VERSION: &str = "2023-06-01";

fn ephemeral() -> Value {
    json!({"type": "ephemeral"})
}

pub fn adapt_request(request: &Value) -> Result<Value, Error> {
    let request = dict(request)?;
    let model = request.get("model").cloned().unwrap_or(Value::Null);
    let empty = Vec::new();
    let messages = match request.get("messages") {
        None => &empty,
        Some(Value::Array(items)) => items,
        Some(_) => return Err(failure("request.messages is not a list")),
    };
    let parameters = dict_or_empty(request.get("parameters"))?;
    let requirements = dict_or_empty(request.get("requirements"))?;
    let output = dict_or_empty(request.get("output"))?;

    let mut system_blocks = Vec::new();
    let mut body_messages = Vec::new();
    for m in messages {
        let m = dict(m)?;
        let role = m.get("role").cloned().unwrap_or(Value::Null);
        let content = m.get("content").cloned().unwrap_or(Value::Null);
        let cache = m.get("cache") == Some(&Value::Bool(true));
        match (role.as_str(), &content) {
            (Some("system"), _) => {
                let mut block = json!({"type": "text", "text": content});
                if cache {
                    // stable prefix worth caching: the provider ignores it silently below its minimum cacheable length
                    block["cache_control"] = ephemeral();
                }
                system_blocks.push(block);
            }
            (Some(r @ ("user" | "assistant")), Value::Array(items)) => {
                let mut blocks = items.iter().map(provider_block).collect::<Result<Vec<_>, _>>()?;
                if cache {
                    // thinking blocks take no cache_control: mark the last block that does
                    if let Some(block) = blocks
                        .iter_mut()
                        .rev()
                        .find(|b| !matches!(b.get("type").and_then(Value::as_str), Some("thinking" | "redacted_thinking")))
                    {
                        block["cache_control"] = ephemeral();
                    }
                }
                body_messages.push(json!({"role": r, "content": blocks}));
            }
            (Some(r @ ("user" | "assistant")), _) => {
                // the last message of a stable history: the provider reads the cache up to here on the next request
                let content =
                    if cache { json!([{"type": "text", "text": content, "cache_control": ephemeral()}]) } else { content };
                body_messages.push(json!({"role": r, "content": content}));
            }
            _ => return Err(failure(format!("message role '{}' has no Anthropic Messages API equivalent", str_of(&role)))),
        }
    }

    let max_output_tokens = parameters.get("max_output_tokens").filter(|v| !v.is_null());
    let Some(max_output_tokens) = max_output_tokens else {
        return Err(failure("Anthropic requires max_tokens; request.parameters.max_output_tokens is absent"));
    };
    let mut body = Map::new();
    body.insert("model".into(), model);
    body.insert("messages".into(), Value::Array(body_messages));
    body.insert("max_tokens".into(), max_output_tokens.clone());
    if !system_blocks.is_empty() {
        body.insert("system".into(), Value::Array(system_blocks));
    }

    let whole = Value::Object(request.clone());
    if uses_native_tools(&whole) {
        check_tool_pairing(messages)?;
        let tools = or(request.get("tools"), &Value::Array(Vec::new())).clone();
        validate_tools(&tools)?;
        let tools = tools.as_array().cloned().unwrap_or_default();
        if !tools.is_empty() {
            // without strict: remote schemas are arbitrary, and the gateway validates the arguments anyway
            let declared: Vec<Value> = tools
                .iter()
                .map(|t| {
                    json!({"name": t["name"], "description": or(t.get("description"), &json!("")), "input_schema": t["input_schema"]})
                })
                .collect();
            body.insert("tools".into(), Value::Array(declared));
        }
        let choice = or(request.get("tool_choice"), &json!("auto")).clone();
        if choice == "none" {
            body.insert("tool_choice".into(), json!({"type": "none"}));
        } else if choice != "auto" {
            return Err(failure(format!("unsupported tool_choice for Anthropic adapter: {}", str_of(&choice))));
        }
    }

    for (from, to) in [("temperature", "temperature"), ("top_p", "top_p")] {
        if let Some(value) = parameters.get(from).filter(|v| !v.is_null()) {
            body.insert(to.into(), value.clone());
        }
    }
    if let Some(stop) = parameters.get("stop").filter(|v| !v.is_null()) {
        body.insert("stop_sequences".into(), stop.clone());
    }

    if truthy(requirements.get("reasoning")) {
        body.insert("output_config".into(), json!({"effort": requirements["reasoning"]}));
    }

    let output_format = or(output.get("format"), &json!("text")).clone();
    match output_format.as_str() {
        Some("json_schema") => {
            let config = body.entry("output_config").or_insert_with(|| json!({}));
            config["format"] = json!({"type": "json_schema", "schema": output.get("schema").cloned().unwrap_or(Value::Null)});
        }
        Some("json") => {
            return Err(failure("a schemaless canonical 'json' output has no equivalent contract used by this adapter"))
        }
        Some("text") => {}
        _ => return Err(failure(format!("unsupported output.format for Anthropic adapter: {}", str_of(&output_format)))),
    }
    Ok(Value::Object(body))
}

/// A canonical content block in the form of the Messages API.
fn provider_block(block: &Value) -> Result<Value, Error> {
    let fields = dict(block)?;
    let field = |key: &str| fields.get(key).cloned().ok_or_else(|| failure(format!("content block without {key}")));
    match fields.get("type").and_then(Value::as_str) {
        Some("text") => Ok(json!({"type": "text", "text": fields.get("text").cloned().unwrap_or(json!(""))})),
        Some("tool_call") => Ok(json!({"type": "tool_use", "id": field("id")?, "name": field("name")?,
                                       "input": or(fields.get("arguments"), &json!({}))})),
        Some("tool_result") => {
            let mut out = json!({"type": "tool_result", "tool_use_id": field("call_id")?, "content": fields.get("content").cloned().unwrap_or(json!(""))});
            if truthy(fields.get("is_error")) {
                out["is_error"] = json!(true);
            }
            Ok(out)
        }
        Some("provider_block") => {
            if fields.get("provider").and_then(Value::as_str) != Some("anthropic") {
                let provider = fields.get("provider").cloned().unwrap_or(Value::Null);
                return Err(failure(format!("a provider block of {} cannot be sent to Anthropic", repr_of(&provider))));
            }
            let inner = or(fields.get("block"), &json!({})).clone();
            dict(&inner)?;
            Ok(inner)
        }
        _ => Err(failure(format!(
            "unsupported content block type for Anthropic adapter: {}",
            str_of(fields.get("type").unwrap_or(&Value::Null))
        ))),
    }
}

/// Posts to the provider and returns its answer as JSON with the duration of the call.
pub fn execute(poster: &dyn Poster, provider_request: &Value) -> Result<(Value, i64), Error> {
    let api_key = std::env::var("ANTHROPIC_API_KEY")
        .ok()
        .filter(|k| !k.is_empty())
        .ok_or_else(|| failure("ANTHROPIC_API_KEY is unavailable"))?;
    let headers = [
        ("x-api-key", api_key),
        ("anthropic-version", ANTHROPIC_VERSION.to_string()),
        ("Content-Type", "application/json".to_string()),
    ];
    let start = Instant::now();
    let answer = post_with_retry(poster, API_URL, &headers, provider_request, ATTEMPTS, &mut sleep_s)?;
    let duration_ms = start.elapsed().as_millis() as i64;
    if answer.status >= 400 {
        return Err(failure(format!("Anthropic request failed ({}): {}", answer.status, answer.body)));
    }
    Ok((json_loads(&answer.body)?, duration_ms))
}

fn truncated(message: &str) -> Error {
    typed("invalid", message, json!({"reason": "output_truncated"}))
}

fn parse_json_answer(raw_text: &str, stop_reason: Option<&Value>) -> Result<Value, Error> {
    json_loads(raw_text).map_err(|err| {
        if stop_reason.and_then(Value::as_str) == Some("max_tokens") {
            truncated("Anthropic stopped at max_tokens before the JSON answer was complete: raise parameters.max_output_tokens")
        } else {
            err
        }
    })
}

/// The output of a request that uses native tools: tool calls, or the final content. Every block is read; an unknown block, a
/// truncated tool call or an answer with neither text nor tool call is an explicit error.
fn normalize_tool_response(provider_response: &Map<String, Value>, output_format: &str) -> Result<Value, Error> {
    let (mut texts, mut tool_calls, mut assistant) = (Vec::new(), Vec::new(), Vec::new());
    for block in provider_response.get("content").and_then(Value::as_array).into_iter().flatten() {
        match block.get("type").and_then(Value::as_str) {
            Some("text") => {
                let text = block.get("text").cloned().unwrap_or(json!(""));
                texts.push(text.as_str().unwrap_or("").to_string());
                assistant.push(json!({"type": "text", "text": text}));
            }
            Some("tool_use") => {
                let call = json!({"id": block.get("id").cloned().unwrap_or(Value::Null), "name": block.get("name").cloned().unwrap_or(Value::Null),
                                  "arguments": or(block.get("input"), &json!({}))});
                let mut turn = call.clone();
                turn["type"] = json!("tool_call");
                tool_calls.push(call);
                assistant.push(turn);
            }
            Some("thinking" | "redacted_thinking") => {
                assistant.push(json!({"type": "provider_block", "provider": "anthropic", "block": block}))
            }
            _ => {
                let kind = str_of(block.get("type").unwrap_or(&Value::Null));
                return Err(typed(
                    "invalid",
                    format!("Anthropic returned an unsupported content block: {kind}"),
                    json!({"reason": "unsupported_block"}),
                ));
            }
        }
    }
    let stop_reason = provider_response.get("stop_reason");
    if !tool_calls.is_empty() {
        if stop_reason.and_then(Value::as_str) == Some("max_tokens") {
            return Err(truncated("Anthropic stopped at max_tokens inside a tool call: raise parameters.max_output_tokens"));
        }
        return Ok(json!({"format": output_format, "content": null, "tool_calls": tool_calls, "assistant_content": assistant}));
    }
    let raw_text = texts.concat();
    if raw_text.is_empty() {
        return Err(typed("invalid", "Anthropic returned neither text nor a tool call", json!({"reason": "empty_output"})));
    }
    let content = if output_format == "json_schema" { parse_json_answer(&raw_text, stop_reason)? } else { json!(raw_text) };
    Ok(json!({"format": output_format, "content": content, "assistant_content": assistant}))
}

pub fn normalize_response(
    provider_response: &Value,
    duration_ms: i64,
    output_format: &str,
    native_tools: bool,
) -> Result<Value, Error> {
    let response = dict(provider_response)?;
    if native_tools {
        let output = normalize_tool_response(response, output_format)?;
        return envelope(response, duration_ms, output);
    }
    let raw_text: String = response
        .get("content")
        .and_then(Value::as_array)
        .into_iter()
        .flatten()
        .filter(|block| block.get("type").and_then(Value::as_str) == Some("text"))
        .map(|block| block.get("text").and_then(Value::as_str).unwrap_or("").to_string())
        .collect();
    let content = if output_format == "json_schema" {
        if raw_text.is_empty() {
            Value::Null
        } else {
            parse_json_answer(&raw_text, response.get("stop_reason"))?
        }
    } else {
        json!(raw_text)
    };
    envelope(response, duration_ms, json!({"format": output_format, "content": content}))
}

fn envelope(provider_response: &Map<String, Value>, duration_ms: i64, output: Value) -> Result<Value, Error> {
    let usage = dict_or_empty(provider_response.get("usage"))?;
    let input_tokens = add(&[
        or_zero(usage.get("input_tokens")),
        or_zero(usage.get("cache_creation_input_tokens")),
        or_zero(usage.get("cache_read_input_tokens")),
    ])?;
    let output_tokens = or_zero(usage.get("output_tokens"));
    Ok(json!({
        "output": output,
        "resolved": {"provider": "anthropic", "model": provider_response.get("model").cloned().unwrap_or(Value::Null)},
        "usage": {
            "input_tokens": input_tokens,
            "output_tokens": output_tokens,
            "total_tokens": add(&[input_tokens.clone(), output_tokens.clone()])?,
            "cached_input_tokens": or_zero(usage.get("cache_read_input_tokens")),
            "cache_creation_input_tokens": or_zero(usage.get("cache_creation_input_tokens")),
        },
        "finish_reason": provider_response.get("stop_reason").cloned().unwrap_or(Value::Null),
        "duration_ms": duration_ms,
    }))
}

/// The format asked for by a canonical request ("text" when it says none).
pub fn output_format_of(request: &Value) -> Result<String, Error> {
    let output = dict_or_empty(dict(request)?.get("output"))?;
    Ok(str_of(or(output.get("format"), &json!("text"))))
}

/// The request of a capacity call, resolved: value, @file or transient Matter.
pub fn request_of(params: &Params) -> Result<Value, Error> {
    let request = params.value("request")?;
    Ok(if truthy(Some(&request)) { request } else { json!({}) })
}

// <brique:capacity name="infer.anthropic">
pub fn infer_anthropic(params: &Params) -> HandlerResult {
    // a model call lasts seconds to minutes: acknowledge at once (`running`), then heartbeat until the answer
    let _alive = params.keepalive();
    let request = request_of(params)?;
    let output_format = output_format_of(&request)?;
    let provider_request = adapt_request(&request)?;
    let (provider_response, duration_ms) = execute(&Https { timeout: Duration::from_secs(120) }, &provider_request)?;
    let response = normalize_response(&provider_response, duration_ms, &output_format, uses_native_tools(&request))?;
    Ok(json!({"response": response}))
}
// </brique:capacity>
