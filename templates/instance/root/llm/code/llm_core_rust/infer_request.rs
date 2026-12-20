/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::time::Instant;
use brique_wrapper::{json, HandlerResult, Params};
use genai::resolver::AuthData;
use serde_json::Value;
use crate::{anthropic_messages, model_configuration, native_tools};
use crate::provider_sdk::{connection_for, invoke, problem, project_response, sdk_request};

// <brique:capacity name="infer.request">
// <brique:section id="#root">
pub fn infer(params: &Params, snapshot: &model_configuration::Snapshot) -> HandlerResult {
    let _alive = params.keepalive();
    let request = anthropic_messages::request_of(params)?;
    let provider = params.get("provider").and_then(Value::as_str)
        .ok_or_else(|| problem("configuration", "invalid_model_selection", "A provider is required"))?;
    let model = request["model"].as_str().filter(|model| !model.trim().is_empty()).ok_or_else(|| {
        problem("configuration", "invalid_model_selection", "An explicit model is required for this route")
    })?;
    if request.get("provider").and_then(Value::as_str).is_some_and(|name| name != provider) {
        return Err(problem("configuration", "invalid_model_selection", "The request and route providers differ").into());
    }
    let connection = connection_for(params, snapshot, provider)?;
    let key = connection.key(provider)?;
    let auth = key.clone().map_or(AuthData::None, AuthData::from_single);
    let format = anthropic_messages::output_format_of(&request)?;
    let (chat, options) = sdk_request(&request, provider, &connection.protocol, &format)?;
    let start = Instant::now();
    let result = invoke(&connection, auth, key.as_deref(), model, chat, options)?;
    let duration = start.elapsed().as_millis() as i64;
    let response = project_response(result, provider, &connection.protocol, &format, duration, native_tools::uses_native_tools(&request))?;
    Ok(json!({"response": response}))
}
// </brique:capacity>
