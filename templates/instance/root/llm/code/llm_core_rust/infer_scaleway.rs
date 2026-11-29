/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::time::Duration;

use brique_wrapper::{json, Error, HandlerResult, Params, Value};

use crate::infer_anthropic::{output_format_of, request_of};
use crate::infer_mistral::{chat_answer, chat_body, first_choice};
use crate::infer_openai::execute_bearer;
use crate::py::{dict, dict_or_empty, or};
use crate::retry::Https;

pub const API_URL: &str = "https://api.scaleway.ai/v1/chat/completions";

pub fn adapt_request(request: &Value) -> Result<Value, Error> {
    chat_body(request, "scaleway", "Scaleway")
}

pub fn normalize_response(provider_response: &Value, duration_ms: i64, output_format: &str) -> Result<Value, Error> {
    let choice = first_choice(dict(provider_response)?)?;
    let message = dict_or_empty(choice.get("message"))?;
    let raw = or(message.get("content"), &json!("")).clone();
    chat_answer(provider_response, raw, duration_ms, output_format, "scaleway")
}

// <brique:capacity name="infer.scaleway">
pub fn infer_scaleway(params: &Params) -> HandlerResult {
    // a model call lasts seconds to minutes: acknowledge at once (`running`), then heartbeat until the answer
    let _alive = params.keepalive();
    let request = request_of(params)?;
    let output_format = output_format_of(&request)?;
    let provider_request = adapt_request(&request)?;
    let (provider_response, duration_ms) =
        execute_bearer(&Https { timeout: Duration::from_secs(120) }, API_URL, "SCW_SECRET_KEY", "Scaleway", &provider_request)?;
    Ok(json!({"response": normalize_response(&provider_response, duration_ms, &output_format)?}))
}
// </brique:capacity>
