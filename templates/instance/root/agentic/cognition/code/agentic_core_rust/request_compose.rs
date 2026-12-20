use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::substrate::conversation::conversation;
use crate::substrate::errors::Res;
use crate::substrate::kinds::EFFECT_KINDS;
use crate::substrate::policy::policy_of;
use crate::substrate::port::Port;
use crate::substrate::schemas::{provider_schema, validate_value};
use crate::substrate::{mcp, memory, remote, py};

pub const CAP: &str = "request.compose";

// <brique:capacity name="request.compose">
// <brique:section id="#root">
pub fn run(_port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let optional = |key| params.get(key).filter(|v| !v.is_null());
    let users = py::list(params.get("user_messages"));
    let tools = params.get("tools").and_then(Value::as_array).map(Vec::as_slice);
    let unavailable = params.get("mcp_unavailable").and_then(Value::as_array).map(Vec::as_slice);
    let request = build_request(&params["pilot"], &params["continuity"], &params["view"], optional("current"), optional("stimulus"),
        optional("correction"), &users, tools, params["tool_choice"].as_str(), unavailable, params["cognitive"].as_str(), params["disposition"].as_str())?;
    Ok(obj(json!({"request": request})))
}
// </brique:capacity>

pub(crate) fn model_of(pilot: &Value) -> (Value, Value) {
    match pilot.get("model") {
        Some(Value::Object(m)) => (m.get("provider").cloned().unwrap_or(Value::Null), m.get("model").cloned().unwrap_or(Value::Null)),
        Some(Value::String(s)) if s.contains('/') => {
            let (provider, name) = s.split_once('/').unwrap_or((s, ""));
            (json!(provider), json!(name))
        }
        Some(Value::String(s)) => (Value::Null, json!(s)),
        _ => (Value::Null, Value::Null),
    }
}

const OUTPUT_GUIDE: &str = "Reply with one JSON object matching the schema. {unused}At least one field must be used.\n\
- intentions: capacities to invoke (target_capacity, parameters, await_response). await_response true: the Response comes back \
to you through a wait_group; false: fire and forget.\n\
- wait_group: only to wait. It waits for all the intentions of this same output with await_response true; list expected only to wait for a \
delegated continuity (type continuity, ref = its id). condition: all | any | first_success | n_of_m (with n), over what it waits for.\n\
- messages: to, kind, content (text, or JSON as text). kind user or pilot is recorded in the history; continuity delivers to another continuity (to = its id).\n\
- A message sent with intentions whose Response you await never states their result: you know it only when the Response comes back.\n\
- Free values (parameters, content, intention_update) are JSON written as text, or a plain string.\n\
- projection_request: ask for another view of the history; alone. projection and correlation are JSON text.\n\
- intention_update: your new current intention. succession: continue in a new continuity from your summary; alone.";

/// Anthropic limits union-typed parameters, so it gets optional properties; the other providers the strict nullable form.
fn schema_style(pilot: &Value) -> &'static str {
    let (provider, _) = model_of(pilot);
    let parameters = py::obj(pilot.get("parameters"));
    let protocol = pilot["model"].get("protocol");
    let upstream = parameters.get("upstream_provider").filter(|u| py::truthy(Some(u)))
        .or_else(|| protocol.filter(|u| py::truthy(Some(u)))).cloned().unwrap_or(provider);
    if upstream == "anthropic" {
        "optional"
    } else {
        "nullable"
    }
}

fn output_guide(style: &str) -> String {
    let unused = if style == "optional" { "Omit every field you do not use. " } else { "Use null for every field you do not use. " };
    OUTPUT_GUIDE.replace("{unused}", unused)
}

pub(crate) fn plain_dumps(value: &Value) -> String {
    py::dumps(value, py::Dumps { sort_keys: false, ensure_ascii: false, compact: false })
}

/// The request is the conversation: the stable system text, the journal as messages with their roles, then what is new.
#[allow(clippy::too_many_arguments)]
pub(crate) fn build_request(
    pilot: &Value,
    continuity: &Value,
    view: &Value,
    current: Option<&Value>,
    stimulus: Option<&Value>,
    correction: Option<&Value>,
    user_messages: &[Value],
    tools: Option<&[Value]>,
    tool_choice: Option<&str>,
    mcp_unavailable: Option<&[Value]>,
    cognitive: Option<&str>,
    disposition: Option<&str>,
) -> Res<Value> {
    let (provider, model) = model_of(pilot);
    let projection = py::obj(Some(view.get("projection").unwrap_or(view)));
    let (frame, history) = conversation(&projection, EFFECT_KINDS); // the cognitive frame opens the system text, once
    // the legacy disposition is the pinned framework then the prompt; an explicit one (prompt_matters) takes the place of both
    let mut system = match disposition {
        Some(d) => vec![d.to_string()],
        None => {
            let mut s = frame;
            s.push(py::str_of(pilot.get("prompt").unwrap_or(&json!(""))));
            s
        }
    };
    let rules = py::list(pilot.get("rules"));
    if !rules.is_empty() {
        system.push(format!("Rules:\n{}", rules.iter().map(|r| format!("- {}", py::str_of(r))).collect::<Vec<_>>().join("\n")));
    }
    let style = schema_style(pilot);
    system.push(output_guide(style));
    if mcp::section(pilot).is_some_and(|s| py::truthy(s.get("servers"))) {
        system.push(mcp::REMOTE_RULE.into());
    }
    if memory::section(pilot).is_some() {
        system.push(memory::RULE.into());
    }
    let capacities: Vec<Value> = memory::known_capacities(pilot)
        .iter()
        .map(|c| json!({"ref": c.get("ref"), "target_type": py::or(c.get("target_type"), json!("user")), "description": c.get("description")}))
        .collect();
    if !capacities.is_empty() {
        system.push(format!("Available capacities (target_capacity = ref):\n{}", plain_dumps(&json!(capacities))));
    }
    if let Some(section) = remote::section(Some(pilot)) {
        system.push(section);
    }
    let policy = policy_of(pilot, None);
    if !policy.forbidden.is_empty() || !policy.forbidden_contexts.is_empty() {
        let mut items = policy.forbidden.clone();
        items.extend(policy.forbidden_contexts.iter().map(|c| format!("anything in {c}")));
        system.push(format!("Never invoke (refused before any effect): {}", items.join(", ")));
    }
    if !policy.allowed.is_empty() || !policy.allowed_contexts.is_empty() {
        let mut items = policy.allowed.clone();
        items.extend(policy.allowed_contexts.iter().map(|c| format!("anything in {c}")));
        system.push(format!("You may invoke only: {} (and read.capacity / read.meaning to read a contract)", items.join(", ")));
    }
    let initial = crate::substrate::states::field(continuity, "initial_intention")?;
    system.push(format!("Initial intention:\n{}", py::dumps(initial, py::Dumps { sort_keys: true, ensure_ascii: false, compact: false })));
    if let Some(cognitive) = cognitive {
        system.push(cognitive.to_string()); // stable for the whole activation: still in the cached prefix
    }
    // the current message is in the history when the projection holds it: the news then only designates it
    let messages_shown = py::list(projection.get("messages"));
    let shown_ids: Vec<Value> = messages_shown.iter().map(|m| m.get("id").cloned().unwrap_or(Value::Null)).collect();
    let designated = match current {
        Some(c) if py::truthy(Some(c)) && shown_ids.contains(c.get("id").unwrap_or(&Value::Null)) => {
            Value::Object(["id", "kind", "from"].iter().filter_map(|k| c.get(*k).map(|v| (k.to_string(), v.clone()))).collect())
        }
        Some(c) => c.clone(),
        None => Value::Null,
    };
    let mut news = obj(json!({"continuity_id": crate::substrate::states::field(continuity, "id")?,
        "current_intention": crate::substrate::states::field(continuity, "current_intention")?, "current_message": designated}));
    if let Some(stimulus) = stimulus {
        news.insert("active_stimulus".into(), Value::Object(py::obj(Some(stimulus)).into_iter().filter(|(k, _)| k != "projection_view").collect()));
    }
    if let Some(unavailable) = mcp_unavailable.filter(|u| !u.is_empty()) {
        news.insert(
            "mcp_unavailable".into(),
            json!(unavailable.iter().map(|u| json!({"server": u.get("server"), "reason": u.get("reason")})).collect::<Vec<_>>()),
        );
    }
    if !user_messages.is_empty() {
        let block = json!({"message_ids": user_messages});
        validate_value("user_message", &block)?;
        news.insert("user_message".into(), block);
    }
    let mut history = history;
    if let Some(Value::Object(last)) = history.last_mut() {
        last.insert("cache".into(), json!(true)); // the end of the history: the provider reads the cache up to here next time
    }
    let mut messages = vec![json!({"role": "system", "content": system.join("\n\n"), "cache": true})];
    messages.extend(history);
    messages.push(json!({"role": "user", "content": plain_dumps(&Value::Object(news))}));
    if let Some(correction) = correction {
        messages.push(json!({"role": "user", "content": plain_dumps(&json!({"validation_error": correction}))}));
    }
    let current_id = current.and_then(|c| c.get("id")).cloned().unwrap_or(Value::Null);
    let mut request = obj(json!({
        "provider": provider, "model": model, "messages": messages,
        "metadata": {"continuity_id": continuity.get("id"), "message_id": current_id, "current_message": current,
            "projection_ids": shown_ids, "projection_definition": projection.get("definition")},
        "parameters": py::or(pilot.get("parameters"), json!({})),
        "requirements": {"provider": provider, "model": model},
        "output": {"format": "json_schema", "schema": remote::output_schema(provider_schema("pilot_output", 0, style)?, Some(pilot))},
    }));
    if let Some(effort) = pilot["model"].get("effort").filter(|value| py::truthy(Some(value))) {
        request.get_mut("requirements").unwrap()["reasoning"] = effort.clone();
    }
    if let Some(tools) = tools.filter(|t| !t.is_empty()) {
        request.insert("tools".into(), json!(tools));
        if let Some(choice) = tool_choice {
            request.insert("tool_choice".into(), json!(choice));
        }
    }
    Ok(Value::Object(request))
}
