/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::time::{Duration, Instant};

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

/// The provider counted: the request's own, or the capacity's parameter when the request names none (absent or null); both
/// must agree when both are given.
pub fn provider_of<'a>(request: &'a Value, provided: Option<&'a Value>) -> Result<&'a str, Error> {
    let provided = provided.filter(|value| !value.is_null());
    let provider = match request.get("provider") {
        None | Some(Value::Null) => provided,
        named => named,
    };
    let provider = provider.and_then(Value::as_str).filter(|name| !name.trim().is_empty())
        .ok_or_else(|| failure("tokens.count requires a provider"))?;
    if provided.is_some_and(|name| name != provider) {
        return Err(failure("The request and counting providers differ"));
    }
    Ok(provider)
}

/// The count the provider answered: its input_tokens (0 when absent). An answer that is not a JSON object, or whose count is
/// not a number, is an error: a count of 0 would hide it.
pub fn input_tokens(counted: &Value) -> Result<i64, Error> {
    let fields = counted.as_object().ok_or_else(|| failure("The provider answered the count with no JSON object"))?;
    match fields.get("input_tokens") {
        None => Ok(0),
        Some(count) => count.as_i64().or_else(|| count.as_f64().map(|f| f as i64))
            .ok_or_else(|| failure("The provider answered the count with no number of input tokens")),
    }
}

/// The whole count, attempts included, as in Python.
const COUNT_TIMEOUT: Duration = Duration::from_secs(60);

// <brique:capacity name="tokens.count">
// <brique:section id="#root">
pub fn tokens_count(params: &Params, snapshot: &Snapshot) -> HandlerResult {
    // the same adaptation as the inference: what is counted is what would be sent
    let request = request_of(params)?;
    let provider = provider_of(&request, params.get("provider"))?;
    let connection = connection_for(params, snapshot, provider)?;
    if connection.protocol != "anthropic" {
        return Err(failure(format!("tokens.count does not count for provider '{provider}'")));
    }
    let body = body_of(&adapt_request_for(&with_count_defaults(&request)?, provider)?)?;
    let mut headers = vec![
        ("anthropic-version", ANTHROPIC_VERSION.to_string()),
        ("Content-Type", "application/json".to_string()),
    ];
    let key = connection.key(provider)?;
    if let Some(key) = &key {
        headers.push(("x-api-key", key.clone()));
    }
    let url = format!("{}/messages/count_tokens", connection.base_url.trim_end_matches('/'));
    let _alive = params.keepalive(); // the provider may take up to 60 s per attempt: the caller keeps hearing from us
    let https = Https { deadline: Instant::now() + COUNT_TIMEOUT };
    let mut sleep = |seconds: f64| sleep_s(https.remaining().map_or(0.0, |left| seconds.min(left.as_secs_f64())));
    // a provider that was not reached (connection, timeout) did not refuse anything: provider_unreachable, as in Python
    let answer = post_with_retry(&https, &url, &headers, &body, ATTEMPTS, &mut sleep)
        .map_err(|_| crate::provider_sdk::provider_error(None))?;
    if !(200..300).contains(&answer.status) {
        let message = crate::provider_sdk::provider_message_of(&answer.body, &key.as_deref().into_iter().collect::<Vec<_>>());
        return Err(crate::provider_sdk::provider_error_with(Some(answer.status), message).into());
    }
    Ok(json!({"input_tokens": input_tokens(&json_loads(&answer.body)?)?}))
}
// </brique:capacity>
