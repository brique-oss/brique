/*
 * Copyright 2026 Nicolas Cassan
 * Licensed under the Apache License, Version 2.0.
 */

//! pilot.infer: one prompt of a Capacity pilot, passed through the continuity: recorded, memoized, validated
//! (code/agentic_core_python/pilot_infer.py). An inference step lasts as long as the model: acknowledged as long-running.

use brique_wrapper::{json, Map, Value};

use crate::mailbox_read::obj;
use crate::substrate::conversation::conversation;
use crate::substrate::errors::{consistency, invalid, not_found, refused, Fault, Res};
use crate::substrate::frame::split_frame;
use crate::substrate::ids::{check_continuity_id, matter_ids, CONTEXT};
use crate::substrate::journal::{append_trace, measure_line, usage_detail};
use crate::substrate::jsonschema::{schema_problems, violations};
use crate::substrate::port::Port;
use crate::substrate::schemas::{extract_json, validate_value};
use crate::substrate::{continuity_store, inference_window, pilot_ref, py};

pub const CAP: &str = "pilot.infer";
/// between the parts of an assembled prompt: fixed, never configurable
pub const PART_SEPARATOR: &str = "\n\n";
const ORDERS: &[&str] = &["matters_first", "parts_first"];

/// The Matters bound under a name of the "@matter" input, in the order given: a slot holds one Matter or several.
pub fn matter_slot(params: &Value, name: &str) -> Res<Vec<Value>> {
    let slot = py::obj(Some(&py::or(params.get("@matter"), json!({})))).get(name).cloned().unwrap_or(Value::Null);
    let entries = match slot {
        Value::Array(list) => list,
        other if py::truthy(Some(&other)) => vec![other],
        _ => Vec::new(),
    };
    let mut refs = Vec::new();
    for (i, entry) in entries.iter().enumerate() {
        let (context, matter_id) = (entry.get("context").and_then(Value::as_str), entry.get("id").and_then(Value::as_str));
        match (context, matter_id) {
            (Some(c), Some(m)) if c.starts_with('/') && !m.trim().is_empty() => refs.push(json!({"context": c, "id": m})),
            _ => return Err(invalid(format!("{name}[{i}] must be a Matter reference"), Map::new())),
        }
    }
    Ok(refs)
}

fn valid_part(part: &Value) -> bool {
    match part {
        Value::String(s) => !s.trim().is_empty(),
        Value::Null => false,
        _ => true,
    }
}

/// A part as text: a string as it is, any other value as compact JSON with its keys in order.
pub fn part_text(part: &Value) -> String {
    match part {
        Value::String(s) => s.clone(),
        other => py::canonical(other),
    }
}

/// The prompt as given: (instructions, texts, matters, order).
fn check_prompt(params: &Value) -> Res<(Option<String>, Option<Vec<Value>>, Vec<Value>, Option<String>)> {
    let instructions = params.get("instructions").filter(|v| !v.is_null());
    let texts = params.get("prompt_parts").filter(|v| !v.is_null());
    let order = params.get("prompt_order").filter(|v| !v.is_null());
    let matters = matter_slot(params, "prompt_matters")?;
    if instructions.is_some() && (texts.is_some() || !matters.is_empty()) {
        return Err(invalid("give instructions, or prompt_parts and/or prompt_matters, not both", Map::new()));
    }
    if let Some(instructions) = instructions {
        let Some(text) = instructions.as_str().filter(|s| !s.trim().is_empty()) else {
            return Err(invalid("instructions must be a non-empty string", Map::new()));
        };
        return Ok((Some(text.to_string()), None, Vec::new(), None));
    }
    if texts.is_none() && matters.is_empty() {
        return Err(invalid("instructions, prompt_parts or prompt_matters is required", Map::new()));
    }
    if let Some(texts) = texts {
        if !texts.as_array().is_some_and(|t| !t.is_empty() && t.iter().all(valid_part)) {
            return Err(invalid("prompt_parts must be a non-empty list of non-empty texts or JSON values (null excepted)", Map::new()));
        }
    }
    if let Some(order) = order {
        if !order.as_str().is_some_and(|o| ORDERS.contains(&o)) {
            return Err(invalid(format!("prompt_order must be one of {}", ORDERS.join(", ")), Map::new()));
        }
    }
    if texts.is_some() && !matters.is_empty() && order.is_none() {
        return Err(invalid("prompt_order is required when both prompt_parts and prompt_matters are given", Map::new()));
    }
    Ok((None, texts.and_then(Value::as_array).cloned(), matters, order.map(py::str_of)))
}

/// The prompt as one text: the Matters (each its substance read as is) and the texts, a blank line between all of them.
fn assemble(port: &dyn Port, texts: Option<Vec<Value>>, matters: &[Value], order: Option<&str>) -> Res<String> {
    let mut read = Vec::new();
    for (i, r) in matters.iter().enumerate() {
        let (context, id) = (py::str_of(&r["context"]), py::str_of(&r["id"]));
        let text = match port.matter_read_text(&context, &id) {
            Err(f) if f.is("NotFound") || f.is("Refused") => {
                // the engine says "refused" for a Matter it does not know: keep the class, say which part
                let mut details = f.details.clone();
                details.extend(py::obj(Some(r)));
                return Err(Fault { message: format!("prompt_matters[{i}] ({context}/{id}) cannot be read: {}", f.message), details, ..f });
            }
            other => other?,
        };
        if text.trim().is_empty() {
            return Err(invalid(format!("prompt_matters[{i}]: the Matter is empty"), py::obj(Some(r))));
        }
        read.push(text);
    }
    let texts: Vec<String> = texts.unwrap_or_default().iter().map(part_text).collect();
    let pieces: Vec<String> = if order == Some("parts_first") { texts.into_iter().chain(read).collect() } else { read.into_iter().chain(texts).collect() };
    Ok(pieces.join(PART_SEPARATOR))
}

/// Identity of one inference step: the same step of the same message with the same content is the same step.
pub fn step_key(message_id: &Value, step: &str, instructions: &str, output_schema: &Value, model: &Value) -> String {
    let blob = py::dumps(
        &json!([message_id, step, instructions, output_schema, {"provider": model["provider"], "model": model["model"]}]),
        py::Dumps { sort_keys: true, ensure_ascii: false, compact: false },
    );
    py::sha256_hex(blob.as_bytes())[..20].to_string()
}

/// Context window declared by the pilot that owns the continuity, when one is known.
fn pilot_window(port: &dyn Port, header: &Value) -> Res<Option<i64>> {
    let reference = crate::substrate::states::field(header, "pilot_ref")?;
    let from = |value: &Value| {
        py::obj(value.get("limits"))
            .get("context_tokens")
            .filter(|item| py::is_int(Some(item)) && item.as_i64().unwrap_or(0) > 0)
            .and_then(Value::as_i64)
    };
    if let Some(window) = from(reference) {
        return Ok(Some(window));
    }
    if pilot_ref::is_capacity(reference) {
        return Ok(None);
    }
    let matter_id = py::str_of(crate::substrate::states::field(reference, "matter_id")?);
    let pilot = port.matter_read(&matter_id, reference.get("context").and_then(Value::as_str))?.content;
    Ok(from(&pilot))
}

// <brique:import name="/root/agentic/continuity/continuity.project" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/continuity/schema/projection_definition" signature="schema" resolution="wrapper_internal">
// <brique:import name="/root/llm/infer" signature="capacity" resolution="engine_external">
// <brique:import name="/root/llm/infer.resolve" signature="capacity" resolution="engine_external">

// <brique:capacity name="pilot.infer">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let _keepalive = port.keepalive();
    // --- #validate ---------------------------------------------------------------------
    // <brique:section id="#validate">
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let run_id = params.get("run_id").cloned().unwrap_or(Value::Null);
    let step = params.get("step").cloned().unwrap_or(Value::Null);
    let output_schema = params.get("output_schema").cloned().unwrap_or(Value::Null);
    let mut model = params.get("model").filter(|value| !value.is_null()).cloned().unwrap_or_else(|| json!({}));
    if !run_id.as_str().is_some_and(|r| !r.is_empty()) {
        return Err(invalid("run_id is required", Map::new()));
    }
    let Some(step) = step.as_str().filter(|s| !s.trim().is_empty()).map(String::from) else {
        return Err(invalid("step is required", Map::new()));
    };
    let (instructions, texts, matters, order) = check_prompt(params)?;
    if !output_schema.is_object() {
        return Err(invalid("output_schema is required", Map::new()));
    }
    if !model.is_object() {
        return Err(invalid("model must be an object", Map::new()));
    }
    let explicit = model.get("provider").is_some() || model.get("model").is_some();
    if explicit && !["provider", "model"].iter().all(|field| model.get(*field).and_then(Value::as_str).is_some_and(|s| !s.trim().is_empty())) {
        return Err(invalid("model must carry provider and model", Map::new()));
    }
    let problems = schema_problems(&output_schema);
    if !problems.is_empty() {
        return Err(invalid(
            format!("output_schema cannot be sent to a structured-output provider: {}", problems.iter().take(4).cloned().collect::<Vec<_>>().join("; ")),
            crate::details! {"problems": problems},
        ));
    }
    let projection = params.get("projection").cloned().unwrap_or(Value::Null);
    if !projection.is_null() {
        validate_value("projection_definition", &projection)?;
    }
    let framework = match params.get("framework") {
        None | Some(Value::Null) => false,
        Some(Value::Bool(b)) => *b,
        Some(_) => return Err(invalid("framework must be a boolean", Map::new())),
    };
    if params.get("input").is_some_and(|i| !i.is_null()) {
        return Err(invalid("input is not a parameter: the data of a step is a part of its prompt (an element of prompt_parts)", Map::new()));
    }
    let limit = match params.get("max_inferences") {
        Some(v) if py::is_int(Some(v)) && v.as_i64().unwrap_or(0) > 0 => v.as_i64().unwrap_or(0).min(pilot_ref::DEFAULT_MAX_INFERENCES),
        _ => pilot_ref::DEFAULT_MAX_INFERENCES,
    };
    // --- #own: the run must own the continuity -----------------------------------------------
    // <brique:section id="#own">
    let ids = matter_ids(&cid)?;
    let owned = (|| -> Res<_> {
        let header = port.matter_read(&ids.continuity, None)?.content;
        let journal = continuity_store::get(port, &cid)?;
        let rt = port.matter_read(&ids.runtime, None)?.content;
        Ok((header, journal, rt))
    })();
    let (header, journal, rt) = match owned {
        Err(f) if f.is("NotFound") => return Err(not_found("the continuity does not exist", crate::details! {"continuity_id": cid})),
        other => other?,
    };
    let window_tokens = pilot_window(port, &header)?;
    let status = crate::substrate::states::field(&rt, "status")?.clone();
    if rt.get("run_id") != Some(&run_id) || !matches!(status.as_str(), Some("running" | "waiting")) {
        return Err(refused("only the run that owns the continuity may infer for it", crate::details! {"continuity_id": cid, "run_id": run_id}));
    }
    let message_id = rt.get("current_message_id").cloned().unwrap_or(Value::Null);
    let instructions = match instructions {
        Some(i) => i,
        None => assemble(port, texts, &matters, order.as_deref())?, // from here on the prompt is one text, however it was given
    };
    // --- #memoize: a recorded step is returned without calling the LLM -------------------------------
    // <brique:section id="#memoize">
    let mut key = step_key(&message_id, step.trim(), &instructions, &output_schema, &model);
    if !explicit {
        let j = continuity_store::lock(&journal);
        if !j.has(&format!("prompt_{cid}_{key}")) {
            for line in j.thread().iter().rev().filter(|line| line["kind"] == "prompt") {
                let recorded = &line["content"]["model"];
                if !recorded["provider"].is_string() || !recorded["model"].is_string() {
                    continue;
                }
                let old_key = step_key(&message_id, step.trim(), &instructions, &output_schema, recorded);
                if line["id"] == format!("prompt_{cid}_{old_key}") {
                    key = old_key;
                    break;
                }
            }
        }
    }
    let (prompt_id, completion_id) = (format!("prompt_{cid}_{key}"), format!("completion_{cid}_{key}"));
    let (done, used, has_prompt, thread) = {
        let j = continuity_store::lock(&journal);
        let used = j
            .thread()
            .iter()
            .filter(|m| m.get("kind").and_then(Value::as_str) == Some("prompt") && py::obj(m.get("correlation")).get("causation_id") == Some(&message_id))
            .count() as i64;
        (j.message(&completion_id), used, j.has(&prompt_id), j.thread().to_vec())
    };
    if let Some(done) = done {
        let content = &done["content"];
        return Ok(obj(json!({"output": crate::substrate::states::field(content, "output")?, "usage": py::or(content.get("usage"), json!({})),
            "step": step, "replayed": true})));
    }
    // --- #bound: runaway cost is refused, not discovered on the invoice ----------------------------------------
    // <brique:section id="#bound">
    if !has_prompt && used >= limit {
        return Err(refused(format!("the message used its {limit} inferences"), crate::details! {"continuity_id": cid, "message_id": message_id, "limit": limit}));
    }
    // --- #prompt: recorded before the model is asked, inside the window of the continuity ------------------------------
    // <brique:section id="#prompt">
    let yielding = || port.yielding();
    let _window = inference_window::hold(&cid, &[], Some(&yielding));
    if !explicit {
        let (done, recorded) = {
            let j = continuity_store::lock(&journal);
            (j.message(&completion_id), j.message(&prompt_id))
        };
        if let Some(done) = done {
            let content = &done["content"];
            return Ok(obj(json!({"output": crate::substrate::states::field(content, "output")?, "usage": py::or(content.get("usage"), json!({})),
                "step": step, "replayed": true})));
        }
        let route = match recorded {
            Some(line) => py::obj(line["content"].get("model")),
            None => port.call("/root/llm/infer.resolve", &json!({}))?,
        };
        model.as_object_mut().unwrap().extend(route);
    }
    let (mut frame, mut history) = (Vec::new(), Vec::new());
    if !projection.is_null() {
        let view = port.call(&format!("{CONTEXT}/continuity/continuity.project"), &json!({"continuity_id": cid, "projection": projection, "mode": "replace"}))?;
        let mut shown = py::obj(Some(&view.get("projection").cloned().unwrap_or(Value::Object(view.clone()))));
        // an interrupted step asked again finds its own prompt in the journal: it is the new prompt, not a message of the history
        let kept: Vec<Value> = py::list(shown.get("messages")).into_iter().filter(|m| m.get("id").and_then(Value::as_str) != Some(prompt_id.as_str())).collect();
        shown.insert("messages".into(), Value::Array(kept));
        (frame, history) = conversation(&shown, &[]);
    } else if framework {
        let (texts, _) = split_frame(&obj(json!({"messages": thread})));
        if texts.is_empty() {
            return Err(consistency("this continuity has no cognitive frame to give", crate::details! {"continuity_id": cid}));
        }
        frame = texts;
    }
    let (provider, model_name) = (py::str_of(&model["provider"]), py::str_of(&model["model"]));
    let mut recorded_model = json!({"provider": provider, "model": model_name});
    if let Some(effort) = model.get("effort") {
        recorded_model["effort"] = effort.clone();
    }
    let correlation = if py::truthy(Some(&message_id)) { json!({"causation_id": message_id}) } else { json!({}) };
    append_trace(
        port,
        &cid,
        "prompt",
        json!({"step": step, "instructions": instructions, "model": recorded_model}),
        Some(&format!("model:{provider}/{model_name}")),
        Some(correlation),
        Some(&prompt_id),
        None,
    )?;
    // --- #infer ------------------------------------------------------------------------------------------------------
    // <brique:section id="#infer">
    let messages: Vec<Value> = if !projection.is_null() {
        let mut messages = Vec::new();
        if !frame.is_empty() {
            messages.push(json!({"role": "system", "content": frame.join(PART_SEPARATOR), "cache": true}));
        }
        let had_history = !history.is_empty();
        messages.extend(history);
        if had_history {
            if let Some(Value::Object(last)) = messages.last_mut() {
                last.insert("cache".into(), json!(true)); // the end of the history: the provider reads the cache up to here next time
            }
        }
        messages.push(json!({"role": "user", "content": instructions}));
        messages
    } else {
        let mut system = frame.clone();
        system.push(instructions.clone());
        let user = py::dumps(&json!({"continuity_id": cid, "step": step}), py::Dumps { sort_keys: false, ensure_ascii: false, compact: false });
        vec![json!({"role": "system", "content": system.join(PART_SEPARATOR), "cache": true}), json!({"role": "user", "content": user})]
    };
    let mut request = json!({
        "provider": provider, "model": model_name, "messages": messages,
        "metadata": {"continuity_id": cid, "step": step},
        "parameters": py::or(model.get("parameters"), json!({})),
        "requirements": {"provider": provider, "model": model_name},
        "output": {"format": "json_schema", "schema": output_schema},
    });
    if let Some(effort) = model.get("effort").filter(|value| py::truthy(Some(value))) {
        request["requirements"]["reasoning"] = effort.clone();
    }
    let payload = port.call("/root/llm/infer", &json!({"request": request, "provider": provider}))?;
    let response = py::or(payload.get("response"), json!({}));
    let mut output = py::obj(Some(&py::or(response.get("output"), json!({})))).get("content").cloned().unwrap_or(Value::Null);
    if let Value::String(text) = &output {
        output = extract_json(text);
    }
    let problems = violations(&output_schema, &output, "$");
    if !problems.is_empty() {
        let shown: Vec<String> = problems.iter().take(8).cloned().collect();
        append_trace(port, &cid, "error", json!({"event": "step_output_invalid", "step": step, "errors": shown}), None,
            Some(json!({"causation_id": prompt_id})), None, None)?;
        return Err(invalid(
            format!("the output of step {} does not conform to its schema: {}", py::repr_str(&step), problems.iter().take(4).cloned().collect::<Vec<_>>().join("; ")),
            crate::details! {"step": step, "errors": problems},
        ));
    }
    let usage = py::or(response.get("usage"), json!({}));
    // --- #complete: the answer is part of the history; #measure: only an inference that saw the journal says how full it is ----
    // <brique:section id="#complete">
    let mut lines = vec![json!({"kind": "completion", "content": {"step": step, "output": output, "usage": usage}, "to": format!("continuity:{cid}"),
        "from": format!("model:{provider}/{model_name}"), "correlation": {"causation_id": prompt_id}, "id": completion_id})];
    // <brique:section id="#measure">
    let tokens = usage.get("input_tokens");
    if !projection.is_null() && py::is_int(tokens) && tokens.and_then(Value::as_i64).unwrap_or(0) > 0 {
        let detail = usage_detail(&usage, Some(&response), window_tokens);
        lines.push(measure_line(message_id.as_str(), tokens.and_then(Value::as_i64).unwrap_or(0), false, Some(&detail)));
    }
    continuity_store::append(port, &cid, &lines)?;
    Ok(obj(json!({"output": output, "usage": usage, "step": step, "replayed": false})))
}
// </brique:capacity>
