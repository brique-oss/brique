use std::collections::HashSet;
use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::pilot_activate::{Ctx, owned_context, window_of, normalize_decision, validate_decision, trace_repairs, what_the_model_wrote};
use crate::request_compose::plain_dumps;
use crate::substrate::errors::{invalid, Res};
use crate::substrate::journal::{trace, usage_detail};
use crate::substrate::pressure::estimate_tokens;
use crate::substrate::schemas::{extract_json, decode_provider_output};
use crate::substrate::port::Port;
use crate::substrate::{remote, mcp, py};

pub const CAP: &str = "inference.decide";

// <brique:import name="/root/agentic/decision/decision.normalize" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/decision/decision.validate" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="inference.decide">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let mut ctx = owned_context(port, params)?;
    let used = py::list(params.get("used_intention_ids")).iter().map(py::str_of).collect();
    let _alive = port.keepalive();
    let (output, said) = infer_valid(&mut ctx, &params["request"], &used)?;
    Ok(obj(json!({"output": output, "said": said, "measured_tokens": ctx.measured_tokens,
        "measured_estimated": ctx.measured_estimated, "measured_detail": ctx.measured_detail,
        "last_finish": ctx.last_finish, "last_tool_output": ctx.last_tool_output})))
}
// </brique:capacity>

pub(crate) fn infer(ctx: &mut Ctx, request: &Value) -> Res<Value> {
    // <brique:section id="#infer">
    let payload = ctx.port.call("/root/llm/infer", &json!({"request": request, "provider": request.get("provider")}))?;
    let response = py::or(payload.get("response"), json!({}));
    let usage = py::or(response.get("usage"), json!({}));
    let reported = usage.get("input_tokens").cloned();
    // the provider reports the exact size of the context it received; an estimation stands in until it does
    ctx.measured_estimated = !(reported.as_ref().is_some_and(|r| py::is_int(Some(r)) && r.as_i64().unwrap_or(0) > 0));
    let measured = if py::truthy(request.get("tools")) { json!([request["messages"], request["tools"]]) } else { request["messages"].clone() };
    ctx.measured_tokens = Some(if ctx.measured_estimated { estimate_tokens(&measured) } else { reported.and_then(|r| r.as_i64()).unwrap_or(0) });
    ctx.last_finish = response.get("finish_reason").and_then(Value::as_str).map(String::from);
    ctx.measured_detail = if ctx.measured_estimated { Map::new() } else { usage_detail(&usage, Some(&response), window_of(ctx)) };
    // <brique:section id="#extract_pilot_output">
    let output = py::or(response.get("output"), json!({}));
    ctx.last_tool_output = if py::truthy(output.get("tool_calls")) { Some(output.clone()) } else { None };
    let mut content = output.get("content").cloned().unwrap_or(Value::Null);
    if let Value::String(text) = &content {
        content = extract_json(text);
    }
    if content.is_object() {
        content = decode_provider_output("pilot_output", &content)?;
    }
    Ok(content)
}

pub(crate) fn infer_valid(ctx: &mut Ctx, request: &Value, used: &HashSet<String>) -> Res<(Value, Value)> {
    let answer = infer(ctx, request)?;
    if let Some(tool_output) = ctx.last_tool_output.clone() {
        return Ok((json!(mcp::TOOL_TURN), tool_output)); // the model called tools: never validated as a pilot_output
    }
    // <brique:section id="#validation">
    let (first, repairs) = normalize_decision(ctx, &ctx.pilot, &answer, used)?;
    // <brique:section id="#trace_repairs">
    trace_repairs(ctx, &repairs)?;
    // <brique:section id="#settle_validation">
    let error = match validate_decision(ctx, &first, used, &remote::addresses(Some(&ctx.pilot))) {
        Ok(valid) => return Ok((valid, first)),
        Err(f) if f.is("InvalidRequest") => f,
        Err(f) => return Err(f),
    };
    // <brique:section id="#correct_if_invalid">
    let errors = error.details.get("errors").cloned().unwrap_or(json!([error.message]));
    let mut content = obj(json!({"event": "validation_error", "errors": errors}));
    content.extend(what_the_model_wrote(ctx, &first));
    trace(ctx.port, &ctx.cid, "error", Value::Object(content))?;
    let mut corrected = request.clone();
    let said = match &first {
        Value::String(s) => s.clone(),
        other => plain_dumps(other),
    };
    if let Some(Value::Array(messages)) = corrected.get_mut("messages") {
        messages.push(json!({"role": "assistant", "content": said}));
        messages.push(json!({"role": "user", "content": plain_dumps(&json!({"validation_error": errors}))}));
    }
    // <brique:section id="#extract_pilot_output">
    let answer = infer(ctx, &corrected)?;
    if let Some(tool_output) = ctx.last_tool_output.clone() {
        return Ok((json!(mcp::TOOL_TURN), tool_output));
    }
    // <brique:section id="#validate_corrected">
    let (second, repairs) = normalize_decision(ctx, &ctx.pilot, &answer, used)?;
    trace_repairs(ctx, &repairs)?;
    match validate_decision(ctx, &second, used, &remote::addresses(Some(&ctx.pilot))) {
        Ok(valid) => Ok((valid, second)),
        Err(f) if f.is("InvalidRequest") => {
            Err(invalid(format!("the pilot output stays invalid after its single correction: {}", f.message), f.details))
        }
        Err(f) => Err(f),
    }
}
