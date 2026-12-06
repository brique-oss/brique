/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::time::Duration;

use brique_wrapper::{json, Error, HandlerResult, Map, Params, Value};

use crate::anthropic_messages::{adapt_request_for, request_of, ANTHROPIC_VERSION};
use crate::model_configuration::Snapshot;
use crate::provider_sdk::connection_for;
use crate::py::{dict, failure, json_loads};
use crate::retry::{post_with_retry, sleep_s, Https, ATTEMPTS};

/// The counting endpoint takes what is read as input; the generation limits are not part of it.
pub fn body_of(provider_request: &Value) -> Result<Value, Error> {
    const KEPT: [&str; 6] = ["model", "messages", "system", "output_config", "tools", "tool_choice"];
    Ok(Value::Object(
        dict(provider_request)?.iter().filter(|(k, _)| KEPT.contains(&k.as_str())).map(|(k, v)| (k.clone(), v.clone())).collect(),
    ))
}

/// The request with the default the adaptation requires (`max_output_tokens`, unused by the count).
pub fn with_count_defaults(request: &Value) -> Result<Value, Error> {
    let mut request = dict(request)?.clone();
    let parameters = request.entry("parameters").or_insert_with(|| json!({}));
    let parameters: &mut Map<String, Value> =
        parameters.as_object_mut().ok_or_else(|| failure("request.parameters is not an object"))?;
    parameters.entry("max_output_tokens").or_insert(json!(1));
    Ok(Value::Object(request))
}

// <brique:capacity name="tokens.count">
pub fn tokens_count(params: &Params, snapshot: &Snapshot) -> HandlerResult {
    // the same adaptation as the inference: what is counted is what would be sent
    let request = request_of(params)?;
    let request_provider = request["provider"].as_str();
    let provided = params.get("provider").and_then(Value::as_str);
    let provider = request_provider.or(provided).filter(|name| !name.trim().is_empty())
        .ok_or_else(|| failure("tokens.count requires a provider"))?;
    if provided.is_some_and(|name| name != provider) {
        return Err(failure("The request and counting providers differ"));
    }
    let connection = connection_for(params, snapshot, provider)?;
    if connection.protocol != "anthropic" {
        return Err(failure(format!("tokens.count does not count for provider '{provider}'")));
    }
    let body = body_of(&adapt_request_for(&with_count_defaults(&request)?, provider)?)?;
    let mut headers = vec![
        ("anthropic-version", ANTHROPIC_VERSION.to_string()),
        ("Content-Type", "application/json".to_string()),
    ];
    if let Some(key) = connection.key(provider)? {
        headers.push(("x-api-key", key));
    }
    let url = format!("{}/messages/count_tokens", connection.base_url.trim_end_matches('/'));
    let answer = post_with_retry(&Https { timeout: Duration::from_secs(60) }, &url, &headers, &body, ATTEMPTS, &mut sleep_s)?;
    if !(200..300).contains(&answer.status) {
        return Err(failure(format!("Anthropic token count failed ({})", answer.status)));
    }
    let counted = json_loads(&answer.body)?;
    let input_tokens = counted.get("input_tokens").and_then(|v| v.as_i64().or_else(|| v.as_f64().map(|f| f as i64))).unwrap_or(0);
    Ok(json!({"input_tokens": input_tokens}))
}
// </brique:capacity>
