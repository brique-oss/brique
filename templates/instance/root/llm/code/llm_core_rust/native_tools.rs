/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! Native tool use in the canonical LLM contract (schema/request.json, schema/response.json): the substrate shared by the
//! provider adapters, no capacity of its own. A request uses native tools when it declares `tools`, or when its history holds
//! tool blocks. A provider is used with native tools only once it is qualified; the others refuse such a request explicitly.

use brique_wrapper::{json, Error, Value};

use crate::py::{dict, failure, repr_of, repr_sorted, str_of, truthy, typed};

pub const TOOL_BLOCKS: [&str; 3] = ["tool_call", "tool_result", "provider_block"];

fn block_type(block: &Value) -> Option<&str> {
    block.get("type").and_then(Value::as_str)
}

fn is_tool_block(block: &Value) -> bool {
    block.is_object() && block_type(block).is_some_and(|kind| TOOL_BLOCKS.contains(&kind))
}

pub fn uses_native_tools(request: &Value) -> bool {
    if truthy(request.get("tools")) {
        return true;
    }
    let messages = request.get("messages").filter(|m| truthy(Some(m))).and_then(Value::as_array);
    messages
        .into_iter()
        .flatten()
        .any(|message| message.get("content").and_then(Value::as_array).is_some_and(|blocks| blocks.iter().any(is_tool_block)))
}

/// The adapters of providers that are not qualified call this first.
pub fn refuse_native_tools(request: &Value, provider: &str) -> Result<(), Error> {
    if uses_native_tools(request) {
        return Err(typed(
            "invalid",
            format!("provider '{provider}' is not qualified for native tools"),
            json!({"reason": "tools_not_supported", "provider": provider}),
        ));
    }
    Ok(())
}

fn text_of(id: Option<&Value>) -> String {
    id.map(str_of).unwrap_or_else(|| "None".into())
}

/// Every tool_call of an assistant message is answered once, by the user messages that follow it and before the next assistant
/// message, with tool results placed before any other block of their message; no result answers an unknown call.
pub fn check_tool_pairing(messages: &[Value]) -> Result<(), Error> {
    let mut pending: Vec<String> = Vec::new();
    for (index, message) in messages.iter().enumerate() {
        let message = dict(message)?;
        let role = message.get("role").and_then(Value::as_str);
        let empty = Vec::new();
        let blocks = message.get("content").and_then(Value::as_array).unwrap_or(&empty);
        for block in blocks {
            dict(block)?;
        }
        match role {
            Some("assistant") => {
                if !pending.is_empty() {
                    return Err(failure(format!(
                        "message {index}: tool calls {} have no result before the next assistant turn",
                        repr_sorted(&pending)
                    )));
                }
                let ids: Vec<Option<&Value>> =
                    blocks.iter().filter(|b| block_type(b) == Some("tool_call")).map(|b| b.get("id")).collect();
                let texts: Vec<String> = ids.iter().map(|id| text_of(*id)).collect();
                let mut distinct = texts.clone();
                distinct.sort();
                distinct.dedup();
                if distinct.len() != texts.len() || ids.iter().any(|id| !truthy(*id)) {
                    return Err(failure(format!("message {index}: tool call ids must be present and distinct")));
                }
                pending = texts;
            }
            Some("user") => {
                let mut seen_other = false;
                for block in blocks {
                    if block_type(block) == Some("tool_result") {
                        if seen_other {
                            return Err(failure(format!("message {index}: a tool result must come before any other block")));
                        }
                        let call_id = block.get("call_id");
                        let text = text_of(call_id);
                        match pending.iter().position(|p| *p == text).filter(|_| call_id.is_some_and(Value::is_string)) {
                            Some(at) => {
                                pending.remove(at);
                            }
                            None => {
                                return Err(failure(format!(
                                    "message {index}: tool result for unknown or already answered call {}",
                                    repr_of(call_id.unwrap_or(&Value::Null))
                                )))
                            }
                        }
                    } else {
                        seen_other = true;
                    }
                }
                if !pending.is_empty() && !blocks.iter().any(|b| block_type(b) == Some("tool_result")) {
                    return Err(failure(format!(
                        "message {index}: tool calls {} are not answered immediately",
                        repr_sorted(&pending)
                    )));
                }
            }
            _ => {
                if blocks.iter().any(is_tool_block) {
                    return Err(failure(format!("message {index}: tool blocks belong to assistant and user messages")));
                }
            }
        }
    }
    if !pending.is_empty() {
        return Err(failure(format!("tool calls {} have no result", repr_sorted(&pending))));
    }
    Ok(())
}

pub fn validate_tools(tools: &Value) -> Result<(), Error> {
    let Some(tools) = tools.as_array() else {
        return Err(failure("request.tools must be a list"));
    };
    let mut names: Vec<&str> = Vec::new();
    for tool in tools {
        let name = tool.as_object().and_then(|t| t.get("name")).and_then(Value::as_str).unwrap_or("");
        if name.is_empty() || names.contains(&name) {
            return Err(failure("every tool has a distinct name"));
        }
        if !tool.get("input_schema").is_some_and(Value::is_object) {
            return Err(failure(format!("tool {} has no input_schema object", crate::py::repr_str(name))));
        }
        names.push(name);
    }
    Ok(())
}
