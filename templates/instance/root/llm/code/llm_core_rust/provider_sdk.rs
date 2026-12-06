/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::sync::OnceLock;
use std::time::{Duration, Instant};

use brique_wrapper::{json, CallError, Error, HandlerResult, Params};
use genai::adapter::AdapterKind;
use genai::chat::{ChatOptions, ChatRequest};
use genai::resolver::{AuthData, Endpoint};
use genai::{Client, ModelIden, ServiceTarget};
use serde_json::{Map, Value};
use sha2::{Digest, Sha256};

use crate::{anthropic_messages, chat_completions, openai_responses, model_configuration, native_tools, py};

pub fn valid_provider(name: &str) -> bool {
    !matches!(name, "fake" | "recorded")
        && name.len() <= 64
        && name.as_bytes().first().is_some_and(|c| c.is_ascii_lowercase() || c.is_ascii_digit())
        && name.bytes().all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || b"_.-".contains(&c))
}

pub struct Connection {
    pub protocol: String,
    pub base_url: String,
    key_required: bool,
}

fn problem(code: &str, reason: &str, message: &str) -> CallError {
    CallError::new(code, message, Map::from_iter([("reason".into(), json!(reason))]))
}

impl Connection {
    pub fn parse(value: &Value) -> Result<Self, CallError> {
        let invalid = || problem("configuration", "invalid_connection", "Invalid model connection");
        let fields = value.as_object().ok_or_else(invalid)?;
        if fields.len() != 3 {
            return Err(invalid());
        }
        let protocol = value["protocol"].as_str().filter(|v| matches!(*v, "anthropic" | "openai-responses" | "openai-chat")).ok_or_else(invalid)?;
        let key_required = match value["authentication"].as_str() {
            Some("api_key") => true,
            Some("none") => false,
            _ => return Err(invalid()),
        };
        let base_url = value["base_url"].as_str().ok_or_else(invalid)?;
        let parsed = reqwest::Url::parse(base_url).map_err(|_| invalid())?;
        if base_url.len() > 1024 || base_url.contains(['?', '#', '\\', ' ', '\t', '\r', '\n'])
            || parsed.host().is_none() || !parsed.username().is_empty() || parsed.password().is_some()
            || !matches!(parsed.scheme(), "http" | "https")
        {
            return Err(invalid());
        }
        if key_required && parsed.scheme() == "http" {
            let host = parsed.host_str().unwrap_or("").trim_matches(['[', ']']);
            if !host.parse::<std::net::IpAddr>().is_ok_and(|ip| ip.is_loopback()) {
                return Err(invalid());
            }
        }
        Ok(Self { protocol: protocol.into(), base_url: base_url.into(), key_required })
    }

    fn credential_name(&self, provider: &str) -> String {
        let digest = Sha256::digest(format!("{provider}\n{}\n{}", self.protocol, self.base_url));
        format!("llm-{}", digest[..24].iter().map(|b| format!("{b:02x}")).collect::<String>())
    }

    pub fn key(&self, provider: &str) -> Result<Option<String>, CallError> {
        if !self.key_required {
            return Ok(None);
        }
        let key = std::env::var("BRIQUE_WRAPPER_SECRETS").ok()
            .and_then(|values| serde_json::from_str::<Map<String, Value>>(&values).ok())
            .and_then(|mut values| values.remove(&self.credential_name(provider)))
            .and_then(|value| value.as_str().map(str::to_owned));
        key.filter(|value| !value.is_empty()).map(Some).ok_or_else(|| {
            problem("configuration", "missing_authentication", "No API key is active for this provider connection")
        })
    }
}

fn client() -> Result<&'static (tokio::runtime::Runtime, Client), Error> {
    static CLIENT: OnceLock<Result<(tokio::runtime::Runtime, Client), String>> = OnceLock::new();
    CLIENT.get_or_init(|| {
        let runtime = tokio::runtime::Builder::new_multi_thread().worker_threads(2).enable_all().build()
            .map_err(|_| "Cannot initialize the inference runtime".to_string())?;
        let transport = reqwest::Client::builder().redirect(reqwest::redirect::Policy::none())
            .connect_timeout(Duration::from_secs(15)).timeout(Duration::from_secs(120)).no_proxy().build()
            .map_err(|_| "Cannot initialize the inference transport".to_string())?;
        let client = Client::builder().with_reqwest(transport).build()
            .map_err(|_| "Cannot initialize the inference SDK".to_string())?;
        Ok((runtime, client))
    }).as_ref().map_err(|message| py::failure(message))
}

fn invoke(connection: &Connection, auth: AuthData, body: Value) -> Result<Value, Error> {
    let adapter = match connection.protocol.as_str() {
        "anthropic" => AdapterKind::Anthropic,
        "openai-responses" => AdapterKind::OpenAIResp,
        _ => AdapterKind::OpenAI,
    };
    let base = connection.base_url.trim_end_matches('/');
    let endpoint = Endpoint::from_owned(format!("{base}/"));
    let auth = if matches!(auth, AuthData::None) {
        let suffix = match adapter {
            AdapterKind::Anthropic => "messages",
            AdapterKind::OpenAIResp => "responses",
            _ => "chat/completions",
        };
        AuthData::RequestOverride { url: format!("{base}/{suffix}"), headers: genai::Headers::default() }
    } else {
        auth
    };
    let model = body["model"].as_str().ok_or_else(|| py::failure("request.model is required"))?;
    let target = ServiceTarget { endpoint, auth, model: ModelIden::new(adapter, model) };
    let options = ChatOptions::default().with_capture_raw_body(true).with_extra_body(body.clone());
    let (runtime, client) = client()?;
    runtime.block_on(async {
        tokio::time::timeout(Duration::from_secs(120), async {
            for attempt in 0..crate::retry::ATTEMPTS {
                match client.exec_chat(target.clone(), ChatRequest::new(vec![]), Some(&options)).await {
                    Ok(response) => return response.captured_raw_body.ok_or_else(|| py::failure("Provider response is empty")),
                    Err(genai::Error::WebModelCall { webc_error, .. }) => {
                        let status = webc_error.status().map(|status| status.as_u16());
                        if attempt + 1 == crate::retry::ATTEMPTS
                            || status.is_some_and(|code| !crate::retry::RETRIABLE_STATUS.contains(&code))
                        {
                            return Err(provider_error(status).into());
                        }
                        let retry_after = webc_error.headers()
                            .and_then(|headers| headers.get("retry-after"))
                            .and_then(|header| header.to_str().ok());
                        let delay = crate::retry::delay_s(attempt, retry_after).max(0.0);
                        tokio::time::sleep(Duration::from_secs_f64(delay)).await;
                    }
                    Err(_) => return Err(provider_error(None).into()),
                }
            }
            Err(provider_error(None).into())
        }).await.unwrap_or_else(|_| Err(provider_error(None).into()))
    })
}

fn provider_error(status: Option<u16>) -> CallError {
    let (reason, message) = match status {
        Some(401 | 403) => ("authentication_refused", "The provider refused access with this API key"),
        Some(404) => ("model_unavailable", "The provider could not find this model or endpoint"),
        Some(429) => ("rate_limit", "The provider reported a rate or quota limit"),
        Some(_) => ("provider_refused", "The provider refused the inference request"),
        None => ("provider_unreachable", "The provider did not return a usable response"),
    };
    let mut details = Map::from_iter([("reason".into(), json!(reason))]);
    if let Some(status) = status {
        details.insert("status".into(), json!(status));
    }
    CallError::new("inference", message, details)
}

pub fn infer(params: &Params, snapshot: &model_configuration::Snapshot) -> HandlerResult {
    let _alive = params.keepalive();
    let request = anthropic_messages::request_of(params)?;
    let provider = params.get("provider").and_then(Value::as_str)
        .ok_or_else(|| problem("configuration", "invalid_model_selection", "A provider is required"))?;
    if request["model"].as_str().is_none_or(|model| model.trim().is_empty()) {
        return Err(problem("configuration", "invalid_model_selection", "An explicit model is required for this route").into());
    }
    if request.get("provider").and_then(Value::as_str).is_some_and(|name| name != provider) {
        return Err(problem("configuration", "invalid_model_selection", "The request and route providers differ").into());
    }
    let connection = connection_for(params, snapshot, provider)?;
    let auth = connection.key(provider)?.map_or(AuthData::None, AuthData::from_single);
    let format = anthropic_messages::output_format_of(&request)?;
    let body = match connection.protocol.as_str() {
        "anthropic" => anthropic_messages::adapt_request_for(&request, provider)?,
        "openai-responses" => sdk_body(&request, provider, true)?,
        _ => sdk_body(&request, provider, false)?,
    };
    let start = Instant::now();
    let raw = invoke(&connection, auth, body)?;
    let duration = start.elapsed().as_millis() as i64;
    let mut response = match connection.protocol.as_str() {
        "anthropic" => anthropic_messages::normalize_response(&raw, duration, &format, native_tools::uses_native_tools(&request))?,
        "openai-responses" => normalize_tools(&raw, duration, &format, provider, true)?,
        _ => normalize_tools(&raw, duration, &format, provider, false)?,
    };
    response["resolved"]["provider"] = json!(provider);
    if let Some(blocks) = response["output"]["assistant_content"].as_array_mut() {
        for block in blocks.iter_mut().filter(|block| block["type"] == "provider_block") {
            block["provider"] = json!(provider);
        }
    }
    Ok(json!({"response": response}))
}

pub fn connection_for(params: &Params, snapshot: &model_configuration::Snapshot, provider: &str) -> Result<Connection, CallError> {
    Connection::parse(model_configuration::connection(params, snapshot, provider)?)
}

pub fn sdk_body(request: &Value, provider: &str, responses: bool) -> Result<Value, Error> {
    let mut plain = request.clone();
    let with_tools = native_tools::uses_native_tools(request);
    if with_tools {
        plain.as_object_mut().ok_or_else(|| py::failure("request must be an object"))?.remove("tools");
        plain["messages"] = json!([]);
    }
    let mut body = if responses { openai_responses::responses_body(&plain)? }
        else { chat_completions::chat_body(&plain)? };
    if !with_tools {
        return Ok(body);
    }
    let messages = request.get("messages").and_then(Value::as_array).map(Vec::as_slice).unwrap_or_default();
    native_tools::check_tool_pairing(messages)?;
    let mut history = Vec::new();
    for message in messages {
        let role = &message["role"];
        let Some(blocks) = message["content"].as_array() else {
            history.push(json!({"role": role, "content": message["content"]}));
            continue;
        };
        let mut text = Vec::new();
        let mut calls = Vec::new();
        let mut reasoning = None;
        for block in blocks {
            match block["type"].as_str() {
                Some("text") => text.push(block["text"].as_str().ok_or_else(|| py::failure("text block must contain text"))?),
                Some("tool_call") => {
                    let args = serde_json::to_string(&block["arguments"])?;
                    if responses {
                        history.push(json!({"type": "function_call", "call_id": block["id"], "name": block["name"], "arguments": args}));
                    } else {
                        calls.push(json!({"id": block["id"], "type": "function", "function": {"name": block["name"], "arguments": args}}));
                    }
                }
                Some("tool_result") => {
                    let content = block["content"].as_str().map(str::to_owned).unwrap_or_else(|| block["content"].to_string());
                    history.push(if responses { json!({"type": "function_call_output", "call_id": block["call_id"], "output": content}) }
                        else { json!({"role": "tool", "tool_call_id": block["call_id"], "content": content}) });
                }
                Some("provider_block") if block["provider"] == provider && responses => history.push(block["block"].clone()),
                Some("provider_block") if block["provider"] == provider && block["block"]["type"] == "reasoning_content" => {
                    reasoning = Some(block["block"]["text"].clone());
                }
                _ => return Err(py::failure("Unsupported message block for the selected provider")),
            }
        }
        if !text.is_empty() || !calls.is_empty() || reasoning.is_some() {
            let mut item = json!({"role": role, "content": text.concat()});
            if !calls.is_empty() {
                item["tool_calls"] = json!(calls);
            }
            if let Some(reasoning) = reasoning {
                item["reasoning_content"] = reasoning;
            }
            history.push(item);
        }
    }
    body[if responses { "input" } else { "messages" }] = json!(history);
    if let Some(tools) = request.get("tools") {
        native_tools::validate_tools(tools)?;
        let mapped: Vec<_> = tools.as_array().unwrap().iter().map(|tool| {
            let mut fields = Map::new();
            if responses { fields.insert("type".into(), json!("function")); }
            fields.insert("name".into(), tool["name"].clone());
            fields.insert("description".into(), json!(tool["description"].as_str().unwrap_or("")));
            fields.insert("parameters".into(), tool["input_schema"].clone());
            if responses { Value::Object(fields) } else { json!({"type": "function", "function": fields}) }
        }).collect();
        if !mapped.is_empty() {
            body["tools"] = json!(mapped);
        }
    }
    if let Some(choice) = request["tool_choice"].as_str() {
        if !matches!(choice, "auto" | "none") {
            return Err(py::failure("Unsupported tool_choice"));
        }
        body["tool_choice"] = json!(choice);
    }
    Ok(body)
}

fn normalize_tools(raw: &Value, duration: i64, format: &str, provider: &str, responses: bool) -> Result<Value, Error> {
    let mut assistant = Vec::new();
    let mut calls = Vec::new();
    let mut tool = |id: &Value, name: &Value, arguments: &Value| -> Result<Value, Error> {
        let args = arguments.as_str().ok_or_else(|| py::failure("Invalid function arguments"))?;
        let call = json!({"id": id, "name": name, "arguments": serde_json::from_str::<Value>(args)?});
        calls.push(call.clone());
        let mut block = call;
        block["type"] = json!("tool_call");
        Ok(block)
    };
    if responses {
        for item in raw["output"].as_array().into_iter().flatten() {
            match item["type"].as_str() {
                Some("function_call") => assistant.push(tool(&item["call_id"], &item["name"], &item["arguments"])?),
                Some("reasoning") => assistant.push(json!({"type": "provider_block", "provider": provider, "block": item})),
                Some("message") => {
                    for part in item["content"].as_array().into_iter().flatten().filter(|item| item["type"] == "output_text") {
                        assistant.push(json!({"type": "text", "text": part["text"]}));
                    }
                }
                _ => {}
            }
        }
    } else {
        let message = &raw["choices"][0]["message"];
        if let Some(reasoning) = message["reasoning_content"].as_str() {
            assistant.push(json!({"type": "provider_block", "provider": provider,
                                  "block": {"type": "reasoning_content", "text": reasoning}}));
        }
        if let Some(text) = message["content"].as_str().filter(|text| !text.is_empty()) {
            assistant.push(json!({"type": "text", "text": text}));
        }
        for item in message["tool_calls"].as_array().into_iter().flatten() {
            assistant.push(tool(&item["id"], &item["function"]["name"], &item["function"]["arguments"])?);
        }
    }
    let read_format = if calls.is_empty() { format } else { "text" };
    let mut response = if responses { openai_responses::normalize_response(raw, duration, read_format)? }
        else { chat_completions::normalize_response(raw, duration, read_format, provider)? };
    if !calls.is_empty() {
        if matches!(response["finish_reason"].as_str(), Some("length" | "max_output_tokens")) {
            return Err(py::failure("The model reached its token limit inside a tool call"));
        }
        response["output"] = json!({"format": format, "content": null, "tool_calls": calls, "assistant_content": assistant});
    } else if !assistant.is_empty() {
        response["output"]["assistant_content"] = json!(assistant);
    }
    Ok(response)
}
