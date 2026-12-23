/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

use std::sync::OnceLock;
use std::time::Duration;

use brique_wrapper::{json, CallError, Error, Params};
use genai::adapter::AdapterKind;
use genai::chat::{
    CacheControl, ChatMessage, ChatOptions, ChatRequest, ChatResponse, ChatResponseFormat, ContentPart, JsonSpec,
    ReasoningEffort, Tool, ToolChoice,
};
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

pub(crate) fn problem(code: &str, reason: &str, message: &str) -> CallError {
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

/// The HTTP transport of the inferences. A proxy given to this wrapper (`HTTPS_PROXY`, `HTTP_PROXY`, `ALL_PROXY`, `NO_PROXY`,
/// by `run.inherit_env`) is followed, and the certificate bundle of `SSL_CERT_FILE` replaces the system's roots, as in
/// Python (X4-14). A bundle that cannot be read stops the transport rather than falling back to other roots.
pub(crate) fn transport() -> Result<reqwest::Client, String> {
    let mut builder = reqwest::Client::builder().redirect(reqwest::redirect::Policy::none())
        .connect_timeout(Duration::from_secs(15)).timeout(Duration::from_secs(120));
    if let Some(path) = std::env::var_os("SSL_CERT_FILE").filter(|path| !path.is_empty()) {
        let certificates = std::fs::read(&path).ok()
            .and_then(|pem| reqwest::Certificate::from_pem_bundle(&pem).ok())
            .filter(|certificates| !certificates.is_empty())
            .ok_or_else(|| "Cannot read the certificate bundle of SSL_CERT_FILE".to_string())?;
        builder = builder.tls_certs_only(certificates);
    }
    builder.build().map_err(|_| "Cannot initialize the inference transport".to_string())
}

fn client() -> Result<&'static (tokio::runtime::Runtime, Client), Error> {
    static CLIENT: OnceLock<Result<(tokio::runtime::Runtime, Client), String>> = OnceLock::new();
    CLIENT.get_or_init(|| {
        let runtime = tokio::runtime::Builder::new_multi_thread().worker_threads(2).enable_all().build()
            .map_err(|_| "Cannot initialize the inference runtime".to_string())?;
        let transport = transport()?;
        let client = Client::builder().with_reqwest(transport).build()
            .map_err(|_| "Cannot initialize the inference SDK".to_string())?;
        Ok((runtime, client))
    }).as_ref().map_err(|message| py::failure(message))
}

pub(crate) fn invoke(
    connection: &Connection,
    auth: AuthData,
    secret: Option<&str>,
    model: &str,
    request: ChatRequest,
    mut options: ChatOptions,
) -> Result<ChatResponse, Error> {
    let secrets: Vec<&str> = secret.into_iter().collect(); // masked in what the provider says back
    let adapter = match connection.protocol.as_str() {
        "anthropic" => AdapterKind::Anthropic,
        "openai-responses" => AdapterKind::OpenAIResp,
        _ => AdapterKind::Custom(1),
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
    let sdk_model = if options.reasoning_effort.is_none() && ReasoningEffort::from_model_name(model).0.is_some() {
        // GenAI treats effort suffixes in model names as shorthand. Brique receives literal identifiers.
        let body = options.extra_body.get_or_insert_with(|| json!({}));
        body["model"] = json!(model);
        format!("{model}-literal")
    } else {
        model.to_owned()
    };
    let target = ServiceTarget { endpoint, auth, model: ModelIden::new(adapter, sdk_model) };
    let (runtime, client) = client()?;
    runtime.block_on(async {
        tokio::time::timeout(Duration::from_secs(120), async {
            for attempt in 0..crate::retry::ATTEMPTS {
                match client.exec_chat(target.clone(), request.clone(), Some(&options)).await {
                    Ok(response) => return Ok(response),
                    Err(genai::Error::WebModelCall { webc_error, .. }) => {
                        let status = webc_error.status().map(|status| status.as_u16());
                        if attempt + 1 == crate::retry::ATTEMPTS
                            || status.is_some_and(|code| !crate::retry::RETRIABLE_STATUS.contains(&code))
                        {
                            let message = match &webc_error {
                                genai::webc::Error::ResponseFailedStatus { body, .. } => provider_message_of(body, &secrets),
                                _ => None,
                            };
                            return Err(provider_error_with(status, message).into());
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

pub(crate) fn provider_error(status: Option<u16>) -> CallError {
    provider_error_with(status, None)
}

/// The refusal of the provider, with an extract of its own message (decision C of review K-05): its `error.message`
/// (or its text), the key and anything that looks like a token masked, at most PROVIDER_MESSAGE_MAX characters.
pub(crate) fn provider_error_with(status: Option<u16>, provider_message: Option<String>) -> CallError {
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
    if let Some(text) = provider_message.filter(|text| !text.is_empty()) {
        details.insert("provider_message".into(), json!(text));
    }
    CallError::new("inference", message, details)
}

/// At most this many characters of the provider's own message are passed on.
pub(crate) const PROVIDER_MESSAGE_MAX: usize = 300;

/// The message a provider gave in the body of a refusal: `error.message`, `error` when it is text, `message`, or the
/// body itself; then cleaned (`clean_provider_message`).
pub(crate) fn provider_message_of(body: &str, secrets: &[&str]) -> Option<String> {
    let text = match serde_json::from_str::<Value>(body) {
        Ok(Value::Object(fields)) => match fields.get("error") {
            Some(Value::Object(error)) => error.get("message").and_then(Value::as_str).map(str::to_owned),
            Some(Value::String(error)) => Some(error.clone()),
            _ => fields.get("message").and_then(Value::as_str).map(str::to_owned),
        }
        .unwrap_or_else(|| body.to_owned()),
        _ => body.to_owned(),
    };
    let cleaned = clean_provider_message(&text, secrets);
    (!cleaned.is_empty()).then_some(cleaned)
}

/// Never pass a secret on: each given secret (8 characters or more) is replaced, the word after "Bearer" is masked,
/// and so is any word holding 32 or more key-like characters in a row (letters, digits, '-', '_'). Whitespace is
/// collapsed and the result cut at PROVIDER_MESSAGE_MAX characters. The same rule as the Python core.
pub(crate) fn clean_provider_message(text: &str, secrets: &[&str]) -> String {
    let mut text = text.to_owned();
    for secret in secrets.iter().filter(|secret| secret.chars().count() >= 8) {
        text = text.replace(secret, "[redacted]");
    }
    let mut words: Vec<String> = Vec::new();
    let mut after_bearer = false;
    for word in text.split_whitespace() {
        let mut run = 0usize;
        let mut longest = 0usize;
        for c in word.chars() {
            if c.is_ascii_alphanumeric() || c == '-' || c == '_' {
                run += 1;
                longest = longest.max(run);
            } else {
                run = 0;
            }
        }
        words.push(if after_bearer || longest >= 32 { "[redacted]".into() } else { word.to_owned() });
        after_bearer = word.eq_ignore_ascii_case("bearer");
    }
    words.join(" ").chars().take(PROVIDER_MESSAGE_MAX).collect()
}


pub(crate) fn sdk_request(request: &Value, provider: &str, protocol: &str, format: &str) -> Result<(ChatRequest, ChatOptions), Error> {
    let request_object = py::dict(request)?;
    let parameters = py::dict_or_empty(request_object.get("parameters"))?;
    let requirements = py::dict_or_empty(request_object.get("requirements"))?;
    let messages = match request.get("messages") {
        Some(Value::Array(messages)) => messages.as_slice(),
        None => &[],
        _ => return Err(py::failure("request.messages is not a list")),
    };
    let mut options = ChatOptions::default().with_capture_raw_body(true);
    if let Some(temperature) = parameters.get("temperature").filter(|value| !value.is_null()) {
        options = options.with_temperature(temperature.as_f64().ok_or_else(|| py::failure("temperature must be numeric"))?);
    }
    if let Some(top_p) = parameters.get("top_p").filter(|value| !value.is_null()) {
        options = options.with_top_p(top_p.as_f64().ok_or_else(|| py::failure("top_p must be numeric"))?);
    }
    if let Some(limit) = parameters.get("max_output_tokens").filter(|value| !value.is_null()) {
        let tokens = limit.as_u64().and_then(|value| u32::try_from(value).ok()).filter(|value| *value > 0)
            .ok_or_else(|| py::failure("max_output_tokens must be a positive integer"))?;
        options = options.with_max_tokens(tokens);
    } else if protocol == "anthropic" {
        return Err(py::failure("Anthropic requires max_tokens; request.parameters.max_output_tokens is absent"));
    }
    if let Some(stop) = parameters.get("stop").filter(|value| !value.is_null()) {
        if protocol == "openai-responses" {
            return Err(py::failure("The Responses protocol does not support stop sequences"));
        }
        options = match stop.as_str() {
            Some(sequence) => options.with_stop_sequence(sequence),
            None => options.with_stop_sequences(serde_json::from_value(stop.clone())?),
        };
    }
    if py::truthy(requirements.get("reasoning")) {
        let effort = requirements["reasoning"].as_str().and_then(ReasoningEffort::from_keyword)
            .ok_or_else(|| py::failure("Unsupported reasoning effort"))?;
        options = options.with_reasoning_effort(effort);
    }
    options = match format {
        "text" => options,
        "json_schema" => options.with_response_format(JsonSpec::new("brique_response", request["output"]["schema"].clone())),
        "json" if protocol != "anthropic" => options.with_response_format(ChatResponseFormat::JsonMode),
        _ => return Err(py::failure(format!("Unsupported output format {format} on this protocol"))),
    };
    let with_tools = native_tools::uses_native_tools(request);
    if with_tools {
        options = match request["tool_choice"].as_str() {
            Some("none") => options.with_tool_choice(ToolChoice::None),
            None | Some("auto") => options,
            _ => return Err(py::failure("Unsupported tool_choice")),
        };
        native_tools::check_tool_pairing(messages)?;
    }
    let mut extra = Map::new();
    if protocol == "openai-responses" && (with_tools || py::truthy(requirements.get("reasoning"))) {
        // Request opaque state for subsequent turns without requesting a reasoning summary.
        extra.insert("include".into(), json!(["reasoning.encrypted_content"]));
    }
    let mut chat = if messages.iter().any(|message| message["content"].as_array().is_some_and(|blocks| {
        blocks.iter().any(|block| block["type"] != "text")
    })) {
        // The SDK may rebuild or reorder native blocks. Preserve the continuation
        // history while the SDK still owns tools, sampling and output options.
        let mut history_request = json!({"model":request["model"],"messages":messages,"parameters":{"max_output_tokens":1}});
        if let Some(tools) = request.get("tools") {
            history_request["tools"] = tools.clone();
        }
        let history = if protocol == "anthropic" {
            anthropic_messages::adapt_request_for(&history_request, provider)?
        } else {
            sdk_body(&history_request, provider, protocol == "openai-responses")?
        };
        extra.extend(["system", "messages", "input"].into_iter().filter_map(|field| {
            history.get(field).cloned().map(|value| (field.to_owned(), value))
        }));
        ChatRequest::new(Vec::new())
    } else {
        ChatRequest::new(messages.iter().map(sdk_message).collect::<Result<Vec<_>, _>>()?)
    };
    if let Some(tools) = request.get("tools").filter(|tools| !tools.is_null()) {
        native_tools::validate_tools(tools)?;
        chat = chat.with_tools(tools.as_array().unwrap().iter().map(|tool| {
            Tool::new(tool["name"].as_str().unwrap())
                .with_description(tool["description"].as_str().unwrap_or(""))
                .with_schema(tool["input_schema"].clone())
        }));
    }
    if !extra.is_empty() {
        options = options.with_extra_body(Value::Object(extra));
    }
    Ok((chat, options))
}

fn sdk_message(message: &Value) -> Result<ChatMessage, Error> {
    let parts = match &message["content"] {
        Value::String(text) => vec![ContentPart::from_text(text)],
        Value::Array(blocks) => blocks.iter().map(|block| {
            block["text"].as_str().map(ContentPart::from_text).ok_or_else(|| py::failure("A text block requires text"))
        }).collect::<Result<Vec<_>, _>>()?,
        _ => return Err(py::failure("A message requires text or content blocks")),
    };
    let chat = match message["role"].as_str() {
        Some("system") => ChatMessage::system(parts),
        Some("user") => ChatMessage::user(parts),
        Some("assistant") => ChatMessage::assistant(parts),
        _ => return Err(py::failure("Unsupported message role")),
    };
    Ok(if message["cache"] == true { chat.with_options(CacheControl::Ephemeral) } else { chat })
}

pub(crate) fn project_response(result: ChatResponse, provider: &str, protocol: &str, format: &str, duration: i64, with_tools: bool) -> Result<Value, Error> {
    let raw = result.captured_raw_body.as_ref().ok_or_else(|| py::failure("Provider response is empty"))?;
    let mut response = if with_tools {
        // Extract opaque continuation blocks and validate the native tool turn in order.
        match protocol {
            "anthropic" => anthropic_messages::normalize_response(raw, duration, format, true)?,
            "openai-responses" => normalize_tools(raw, duration, format, provider, true)?,
            _ => normalize_tools(raw, duration, format, provider, false)?,
        }
    } else {
        let finish = if protocol == "openai-responses" {
            openai_responses::finish_reason(raw)?
        } else {
            json!(result.stop_reason.as_ref().map(|reason| reason.raw()))
        };
        let text = result.texts().concat();
        let content = match format {
            "text" => json!(text),
            _ if text.is_empty() => Value::Null,
            _ if protocol == "anthropic" => anthropic_messages::parse_json_answer(&text, raw.get("stop_reason"))?,
            _ => serde_json::from_str(&text)?,
        };
        let usage = if protocol == "anthropic" {
            json!({"input_tokens": 0, "output_tokens": 0, "total_tokens": 0, "cached_input_tokens": 0, "cache_creation_input_tokens": 0})
        } else {
            json!({"input_tokens": null, "output_tokens": null, "total_tokens": null})
        };
        json!({
            "output": {"format": format, "content": content},
            "resolved": {"provider": provider, "model": raw["model"]},
            "usage": usage,
            "finish_reason": finish,
            "duration_ms": duration,
        })
    };
    response["resolved"]["provider"] = json!(provider);
    for (field, tokens) in [("input_tokens", result.usage.prompt_tokens), ("output_tokens", result.usage.completion_tokens),
                            ("total_tokens", result.usage.total_tokens)] {
        if let Some(tokens) = tokens {
            response["usage"][field] = json!(tokens);
        }
    }
    if let Some(details) = result.usage.prompt_tokens_details {
        for (field, tokens) in [("cached_input_tokens", details.cached_tokens), ("cache_creation_input_tokens", details.cache_creation_tokens)] {
            if let Some(tokens) = tokens {
                response["usage"][field] = json!(tokens);
            }
        }
    }
    if let Some(blocks) = response["output"]["assistant_content"].as_array_mut() {
        for block in blocks.iter_mut().filter(|block| block["type"] == "provider_block") {
            block["provider"] = json!(provider);
        }
    }
    Ok(response)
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

#[cfg(test)]
mod provider_message_tests {
    //! The same cases as code/llm_core_python/tests/test_provider_message.py (decision C of review K-05).
    use super::*;

    const KEY: &str = "sk-ant-api03-ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcdef";

    #[test]
    fn the_message_of_the_provider_reaches_the_caller() {
        let body = r#"{"type":"error","error":{"type":"invalid_request_error","message":"temperature: not supported for this model"}}"#;
        let message = provider_message_of(body, &[KEY]);
        assert_eq!(message.as_deref(), Some("temperature: not supported for this model"));
        let error = provider_error_with(Some(400), message.clone());
        assert_eq!(error.code, "inference");
        assert_eq!(
            Value::Object(error.details),
            json!({"reason": "provider_refused", "status": 400, "provider_message": message.unwrap()})
        );
        assert_eq!(provider_message_of(r#"{"error": "model gone"}"#, &[KEY]).as_deref(), Some("model gone"));
    }

    #[test]
    fn a_secret_never_leaves() {
        assert_eq!(clean_provider_message(&format!("invalid x-api-key {KEY}"), &[KEY]), "invalid x-api-key [redacted]");
        assert_eq!(clean_provider_message("Authorization: Bearer abc.def", &[]), "Authorization: Bearer [redacted]");
        assert_eq!(clean_provider_message(&format!("token {} refused", "a".repeat(40)), &[]), "token [redacted] refused");
        assert_eq!(clean_provider_message("  two\n\nlines  ", &[]), "two lines");
        assert_eq!(clean_provider_message(&"word ".repeat(200), &[]).chars().count(), 300);
    }
}

#[cfg(test)]
mod transport_tests {
    //! The transport to a provider, as code/llm_core_python/tests/test_provider_transport.py: a provider that cannot be
    //! reached is provider_unreachable (X4-13), and a proxy given to the wrapper is followed (X4-14). One test, since the
    //! proxy is read from the environment of the process.
    use std::time::Instant;
    use super::*;
    use std::io::{Read, Write};
    use std::net::TcpListener;
    use std::sync::atomic::{AtomicUsize, Ordering};
    use std::sync::Arc;

    const PROXY_VARIABLES: [&str; 4] = ["http_proxy", "HTTP_PROXY", "https_proxy", "HTTPS_PROXY"];

    fn closed_port() -> u16 {
        TcpListener::bind("127.0.0.1:0").unwrap().local_addr().unwrap().port()
    }

    /// A proxy on the loopback that refuses every request (403) and counts them.
    fn proxy() -> (String, Arc<AtomicUsize>) {
        let socket = TcpListener::bind("127.0.0.1:0").unwrap();
        let address = format!("http://{}", socket.local_addr().unwrap());
        let seen = Arc::new(AtomicUsize::new(0));
        let count = seen.clone();
        std::thread::spawn(move || {
            for stream in socket.incoming() {
                let Ok(mut stream) = stream else { return };
                count.fetch_add(1, Ordering::SeqCst);
                let mut request = Vec::new();
                let mut buffer = [0u8; 4096];
                while !request.windows(4).any(|w| w == b"\r\n\r\n") {
                    match stream.read(&mut buffer) {
                        Ok(0) | Err(_) => break,
                        Ok(n) => request.extend_from_slice(&buffer[..n]),
                    }
                }
                let body = r#"{"error":{"message":"proxy says no"}}"#;
                let answer = format!(
                    "HTTP/1.1 403 Forbidden\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{body}",
                    body.len()
                );
                let _ = stream.write_all(answer.as_bytes());
            }
        });
        (address, seen)
    }

    fn connection(protocol: &str, base_url: &str) -> Connection {
        Connection::parse(&json!({"protocol": protocol, "base_url": base_url, "authentication": "none"})).unwrap()
    }

    #[test]
    fn transport_to_a_provider() {
        for name in PROXY_VARIABLES {
            std::env::remove_var(name);
        }
        // a provider that refuses the connection was not reached: provider_unreachable for every protocol
        let unreachable = format!("http://127.0.0.1:{}/v1", closed_port());
        for protocol in ["anthropic", "openai-responses", "openai-chat"] {
            let request = ChatRequest::new(vec![ChatMessage::user("hi")]);
            let error = invoke(&connection(protocol, &unreachable), AuthData::None, None, "m", request, ChatOptions::default())
                .err().expect("the call fails");
            let error = error.downcast_ref::<CallError>().expect("a typed error");
            assert_eq!(error.details, *json!({"reason": "provider_unreachable"}).as_object().unwrap(), "{protocol}");
        }

        // a proxy given to the wrapper is followed by the inference transport and by the count
        let (address, seen) = proxy();
        for name in PROXY_VARIABLES {
            std::env::set_var(name, &address);
        }
        let transport = transport().unwrap();
        let runtime = tokio::runtime::Builder::new_current_thread().enable_all().build().unwrap();
        let status = runtime.block_on(async {
            transport.post("http://provider.invalid/v1/chat/completions").body("{}").send().await.map(|answer| answer.status())
        });
        assert_eq!(status.ok().map(|status| status.as_u16()), Some(403), "the inference went through the proxy");
        let https = crate::retry::Https { deadline: Instant::now() + Duration::from_secs(10) };
        // the count tunnels through the proxy (CONNECT, even for an http target): the proxy refuses it, and was reached
        let answer = crate::retry::Poster::post(&https, "http://provider.invalid/v1/messages/count_tokens", &[], &json!({}));
        assert_eq!(answer.err().map(|err| err.0), Some("the proxy refused the connection".to_string()), "the count went through the proxy");
        for name in PROXY_VARIABLES {
            std::env::remove_var(name);
        }
        assert_eq!(seen.load(Ordering::SeqCst), 2);
    }
}
