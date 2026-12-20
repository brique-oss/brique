use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::substrate::cas::update;
use crate::substrate::controls::set_intention;
use crate::substrate::errors::{agentic, invalid, refused, Fault, Res};
use crate::substrate::ids::{check_continuity_id, matter_ids, new_id, CONTEXT};
use crate::substrate::journal::{append_trace, trace};
use crate::substrate::policy::policy_of;
use crate::substrate::port::{Port, SharedPort};
use crate::substrate::schemas::validate_value;
use crate::substrate::{event, inference_window, remote, mcp, py};
use crate::pilot_activate::{Ctx, MAX_REFUSALS, refusal_of, decide_succession, project, complete_group, inflight,
    build_response_message, note_abandoned, mcp_status_answer, delivery_attempts, delivery_backoff_s, groups_of, status_of, stimulus_of, execution_error, await_timeout_s, recoverable};

pub const CAP: &str = "decision.apply";

// <brique:import name="/root/agentic/mailbox/mailbox.send" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/continuity/continuity.succeed" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/continuity/continuity.project" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="decision.apply">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    if !port.called_by("/root/agentic/runtime", "pilot.activate") {
        return Err(refused("decision.apply requires the active pilot protocol", Map::new()));
    }
    let cid = check_continuity_id(params.get("continuity_id"))?;
    let ids = matter_ids(&cid)?;
    let state = port.matter_read(&ids.runtime, None)?.content;
    let run_id = params["run_id"].as_str().filter(|v| !v.is_empty()).ok_or_else(|| refused("the run no longer owns the continuity", Map::new()))?;
    if state["run_id"].as_str() != Some(run_id) {
        return Err(refused("the run no longer owns the continuity", Map::new()));
    }
    let mut ctx = Ctx {
        port,
        cid: cid.clone(),
        ids,
        pilot: params["pilot"].clone(),
        run_id: Some(run_id.to_string()),
        lineage_id: py::str_of(&params["lineage_id"]),
        measured_tokens: None,
        measured_estimated: false,
        measured_detail: Map::new(),
        last_finish: None,
        capacity_ref: params.get("capacity_ref").filter(|v| !v.is_null()).cloned(),
        compaction_failed: false,
        refusals: params["refusals"].as_i64().unwrap_or(0),
        pilot_ref: params["pilot_ref"].clone(),
        absorbed: py::list(params.get("absorbed")),
        mcp_projection: None,
        last_tool_output: None,
        cognitive_vocabulary: None,
        cognitive_unavailable: None,
        cognitive_message: None,
        cognitive_instances: None,
        disposition: None,
        disposition_error: None,
    };
    let mut result = obj(apply(&mut ctx, &params["output"])?);
    result.insert("refusals".into(), json!(ctx.refusals));
    result.insert("absorbed".into(), json!(ctx.absorbed));
    Ok(result)
}
// </brique:capacity>

/// Order: intention_update, projection_request, wait_group, intentions, messages.
pub(crate) fn apply(ctx: &mut Ctx, output: &Value) -> Res<Value> {
    let mut succeeded: Vec<String> = Vec::new();
    // --- #check_policy: the whole output is refused, with no effect at all, when one intention addresses what the pilot may not ---------
    let policy = policy_of(&ctx.pilot, ctx.capacity_ref.as_ref());
    let asked: Vec<Value> = py::list(output.get("intentions")).into_iter().filter(Value::is_object).collect();
    let refused_ones: Vec<(Value, String)> = asked.iter().filter_map(|i| refusal_of(i, &policy).map(|why| (i.clone(), why))).collect();
    let message_count = py::list(output.get("messages")).len();
    if !refused_ones.is_empty() {
        let failed_id = refused_ones[0].0.get("id").cloned().unwrap_or(Value::Null);
        let detail: Vec<String> = refused_ones
            .iter()
            .map(|(i, why)| format!("intention:{} {} ({why})", py::str_of(&i["id"]), py::str_of(i.get("target_capacity").unwrap_or(&Value::Null))))
            .collect();
        let mut remaining: Vec<String> = asked.iter().filter(|i| i.get("id") != Some(&failed_id)).map(|i| format!("intention:{}", py::str_of(&i["id"]))).collect();
        remaining.extend((0..message_count).map(|n| format!("message:{n}")));
        let result = json!({"succeeded": [], "failed": format!("intention:{}", py::str_of(&failed_id)),
            "error": format!("refused by the pilot policy before any effect: {}", detail.join("; ")), "remaining": remaining});
        validate_value("execution_result", &result)?;
        let mut content = obj(json!({"event": "intentions_refused"}));
        content.extend(obj(result.clone()));
        trace(ctx.port, &ctx.cid, "error", Value::Object(content))?;
        ctx.refusals += 1;
        if ctx.refusals >= MAX_REFUSALS {
            return Err(agentic(format!("the pilot asked {} times in a row for what its policy refuses", ctx.refusals), Map::new()));
        }
        return Ok(json!({"state": "again", "stimulus": stimulus_of(&result)}));
    }
    ctx.refusals = 0;

    // <brique:section id="#update_intention">
    if let Some(update) = output.get("intention_update").filter(|u| !u.is_null()) {
        set_intention(ctx.port, &ctx.cid, &ctx.ids, update)?;
        trace(ctx.port, &ctx.cid, "event", json!({"event": "intention_update", "intention": update}))?;
        succeeded.push("intention_update".into());
    }
    if let Some(succession) = output.get("succession").filter(|s| py::truthy(Some(s))) {
        return decide_succession(ctx, succession);
    }
    // <brique:section id="#projection_request">
    if let Some(request) = output.get("projection_request").filter(|r| py::truthy(Some(r))) {
        trace(ctx.port, &ctx.cid, "projection", json!({"event": "projection_request", "request": request}))?;
        let mode = request.get("mode").cloned().unwrap_or(json!("merge"));
        let view = project(ctx, crate::substrate::states::field(request, "projection")?, &py::str_of(&mode), request.get("budget").unwrap_or(&Value::Null))?;
        let selected = crate::substrate::states::field(&Value::Object(view.clone()), "selected_message_ids")?.clone();
        let omitted = crate::substrate::states::field(&Value::Object(view.clone()), "omitted_count")?.clone();
        trace(ctx.port, &ctx.cid, "projection", json!({"event": "projection_result", "selected_message_ids": selected, "omitted_count": omitted}))?;
        return Ok(json!({"state": "again", "stimulus": {"kind": "projection", "projection_view": view, "selected_message_ids": selected}}));
    }
    let group = output.get("wait_group").filter(|g| py::truthy(Some(g))).cloned();
    if let Some(g) = &group {
        // <brique:section id="#create_wait_group">
        create_wait_group(ctx, g)?;
        succeeded.push(format!("wait_group:{}", py::str_of(&g["id"])));
    }
    // <brique:section id="#execute_intentions">
    let intentions = py::list(output.get("intentions"));
    for (index, intention) in intentions.iter().enumerate() {
        match emit(ctx, intention) {
            Ok(()) => succeeded.push(format!("intention:{}", py::str_of(&intention["id"]))),
            Err(f) => {
                // an effect failed: stop, keep earlier effects, hand the real state back to cognition
                let mut remaining: Vec<String> = intentions[index + 1..].iter().map(|i| format!("intention:{}", py::str_of(&i["id"]))).collect();
                remaining.extend((0..message_count).map(|n| format!("message:{n}")));
                let result = json!({"succeeded": succeeded, "failed": format!("intention:{}", py::str_of(&intention["id"])), "error": f.text(), "remaining": remaining});
                validate_value("execution_result", &result)?;
                if let Some(g) = &group {
                    complete_group(ctx, &g["id"], &[])?; // the failed decision's wait is void: cognition re-decides
                }
                execution_error(ctx, &result)?;
                return Ok(json!({"state": "again", "stimulus": stimulus_of(&result)}));
            }
        }
    }
    let messages = py::list(output.get("messages"));
    let rt_before = ctx.port.matter_read(&ctx.ids.runtime, None)?.content;
    let final_step =
        intentions.is_empty() && group.is_none() && !groups_of(&rt_before).iter().any(|g| matches!(status_of(g), Some("waiting" | "satisfied")));
    let current_message_id = rt_before.get("current_message_id").cloned().unwrap_or(Value::Null);
    // <brique:section id="#send_messages">
    for (index, message) in messages.iter().enumerate() {
        match send_message(ctx, message, &current_message_id, final_step && index == messages.len() - 1) {
            Ok(()) => succeeded.push(format!("message:{index}")),
            Err(f) => {
                let remaining: Vec<String> = (index + 1..messages.len()).map(|n| format!("message:{n}")).collect();
                let result = json!({"succeeded": succeeded, "failed": format!("message:{index}"), "error": f.text(), "remaining": remaining});
                execution_error(ctx, &result)?;
                if let Some(g) = &group {
                    complete_group(ctx, &g["id"], &[])?;
                }
                return Ok(json!({"state": "again", "stimulus": stimulus_of(&result)}));
            }
        }
    }
    let rt = ctx.port.matter_read(&ctx.ids.runtime, None)?.content;
    if groups_of(&rt).iter().any(|g| matches!(status_of(g), Some("waiting" | "satisfied"))) {
        return Ok(json!({"state": "waiting", "stimulus": null}));
    }
    Ok(json!({"state": "complete", "stimulus": null}))
}

/// Materialized BEFORE any awaited intention is invoked, so no Response can precede its wait.
pub(crate) fn create_wait_group(ctx: &Ctx, group: &Value) -> Res<()> {
    let run = ctx.run();
    update(ctx.port, &ctx.ids.runtime, &ctx.cid, "runtime", |mut f| {
        if f.get("run_id") != Some(&run) {
            return Err(refused("the run no longer owns the continuity", Map::new()));
        }
        let groups = f.get_mut("active_wait_groups").and_then(Value::as_array_mut).ok_or_else(|| Fault::other("KeyError", "'active_wait_groups'"))?;
        if groups.iter().any(|g| g.get("id") == group.get("id")) {
            return Ok((None, ()));
        }
        groups.push(group.clone());
        Ok((Some(f), ()))
    })?;
    trace(ctx.port, &ctx.cid, "event", json!({"event": "wait_group_created", "wait_group": group}))?;
    Ok(())
}

pub(crate) fn emit(ctx: &Ctx, intention: &Value) -> Res<()> {
    let to_type = py::str_of(&py::or(intention.get("target_type"), json!("user")));
    let target = py::str_of(&py::or(intention.get("target_capacity"), json!("")));
    let params = py::obj(intention.get("parameters"));
    if py::truthy(intention.get("await_response"))
        && target.ends_with("/pilot.activate")
        && params.get("continuity_id").and_then(Value::as_str) == Some(ctx.cid.as_str())
        && !py::truthy(params.get("wake"))
    {
        return Err(invalid("a continuity cannot wait for its own activation", Map::new())); // it would wait for the run that is asking
    }
    let id = crate::substrate::states::field(intention, "id")?.clone();
    let target_capacity = crate::substrate::states::field(intention, "target_capacity")?.clone();
    let await_response = crate::substrate::states::field(intention, "await_response")?.clone();
    let journal_parameters = match intention.as_object().and_then(|o| o.get("journal_parameters")) {
        Some(p) => p.clone(),
        None => intention.get("parameters").cloned().unwrap_or(Value::Null),
    };
    let instance = remote::instance_of(intention);
    let dispatch = remote::dispatch_ref(&py::str_of(&target_capacity), &instance);
    let mut line = json!({"id": id, "target_capacity": target_capacity, "parameters": journal_parameters, "await_response": await_response});
    if remote::is_remote(&instance) {
        line["instance"] = json!(instance); // where it went: the journal names the instance of a remote intention
    }
    append_trace(
        ctx.port,
        &ctx.cid,
        "capacity_intention",
        line,
        Some(&dispatch),
        Some(json!({"intention_id": id})),
        Some(&format!("intention_{}_{}", ctx.cid, py::str_of(&id))),
        None,
    )?;
    let parameters = py::or(intention.get("parameters"), json!({}));
    if !py::truthy(Some(&await_response)) {
        // <brique:section id="#invoke_fire_and_forget">
        return ctx.port.fire_and_forget(&dispatch, &parameters, &to_type);
    }
    let key = (ctx.cid.clone(), py::str_of(&id));
    inflight(|s| s.insert(key.clone()));
    // The native decision runs inside the active pilot. Keep the actual caller
    // address when its awaited intention continues in a background task.
    let port = ctx.port.for_capacity(&ctx.port.from_cap());
    let (cid, intention) = (ctx.cid.clone(), intention.clone());
    // it runs beside the cognitive loop: the pilot is not blocked by slow members of a wait group
    let discovery = remote::discovery_instances(&intention, &if ctx.capacity_ref.is_none() { remote::addresses(Some(&ctx.pilot)) } else { Vec::new() });
    let discovery_timeout = remote::timeout_of(Some(&ctx.pilot));
    // <brique:section id="#invoke_awaited">
    ctx.port.spawn(Box::new(move || awaited(&port, &cid, &intention, &to_type, discovery, discovery_timeout)));
    Ok(())
}

/// Invoke and wait for the Response, then deliver it as a capacity_response message. A thread of its own is an outside writer of the
/// journal: it never has the identity of the loop.
fn awaited(shared: &SharedPort, cid: &str, intention: &Value, to_type: &str, discovery: Option<Vec<String>>, discovery_timeout: f64) {
    inference_window::forget_role();
    let port = shared.as_ref();
    let target = py::str_of(&intention["target_capacity"]);
    let parameters = py::or(intention.get("parameters"), json!({}));
    let mut response = if let Some(instances) = discovery {
        // discovery over the instances: one merged Response, with who answered
        let answers = remote::ask_all(port, &target, &parameters, to_type, &instances, discovery_timeout, Some(await_timeout_s()));
        remote::discovery_response(&target, &parameters, &answers)
    } else {
        let dispatch = remote::dispatch_ref(&target, &remote::instance_of(intention));
        match port.call_capacity_response(&dispatch, &parameters, to_type, Some(await_timeout_s()), None) {
            Ok(r) => Value::Object(r),
            Err(f) => json!({"status": "error", "error": {"origin": "wrapper", "code": "internal", "message": format!("no Response obtained: {}", f.text())}}),
        }
    };
    inflight(|s| s.remove(&(cid.to_string(), py::str_of(&intention["id"]))));
    if target == mcp::CALL_CAPACITY && status_of(&response) != Some("ok") {
        // an error answer says nothing of the call itself, so the gateway is asked
        if let Some(known) = mcp_status_answer(port, &py::str_of(&intention["id"])) {
            response = known;
        }
    }
    // <brique:section id="#record_response">
    // <brique:section id="#build_response_message">
    let message = build_response_message(cid, intention, &response);
    let mut last: Option<Fault> = None;
    for attempt in 0..delivery_attempts() {
        // <brique:section id="#deliver_response">
        match port.call(&format!("{CONTEXT}/mailbox/mailbox.send"), &json!({"continuity_id": cid, "message": message})) {
            Ok(_) => return,
            Err(f) if f.is("Refused") => return, // the same Response was already delivered (idempotent retry)
            Err(f) if f.is("IdentityConflict") => {
                // another message holds this id: this real Response is not delivered
                note_abandoned(port, cid, &intention["id"], &f);
                return;
            }
            Err(f) if f.is("NotFound") || f.is("ConsistencyError") => return, // the continuity was deleted meanwhile
            Err(f) if recoverable(&f) => {
                last = Some(f); // transient or not: delivery is idempotent, so ask again
                event::sleep(delivery_backoff_s() * f64::powi(2.0, attempt as i32));
            }
            Err(_) => return, // Python lets it end the task: nobody reads it
        }
    }
    // no one reads a background task: the loss is written where the continuity can see it
    let error = last.map(|f| f.text()).unwrap_or_else(|| "None".into());
    let _ = trace(port, cid, "error", json!({"event": "response_delivery_failed", "intention_id": intention["id"], "error": error}));
}

/// The canonical Message of a Response: never send the raw Response to mailbox.send.
fn send_message(ctx: &Ctx, pilot_message: &Value, current_message_id: &Value, ends_chain: bool) -> Res<()> {
    let kind = crate::substrate::states::field(pilot_message, "kind")?.clone();
    let to = crate::substrate::states::field(pilot_message, "to")?.clone();
    let mut correlation = py::obj(pilot_message.get("correlation"));
    let out_id = new_id("out");
    // The line of the journal says which message it answers, and (the last message of a step that ends the chain) that the treatment is
    // complete. What goes to another continuity keeps the correlation the model gave.
    let mut line_correlation = correlation.clone();
    if py::truthy(Some(current_message_id)) {
        line_correlation.insert("causation_id".into(), current_message_id.clone());
    }
    let mut content = obj(json!({"event": "message_out", "kind": kind, "content": crate::substrate::states::field(pilot_message, "content")?}));
    if ends_chain {
        content.insert("ends_chain".into(), json!(true));
    }
    append_trace(ctx.port, &ctx.cid, "pilot", Value::Object(content), Some(&py::str_of(&to)), Some(Value::Object(line_correlation)), Some(&out_id), None)?;
    if kind == "continuity" {
        let target = check_continuity_id(Some(&to))?;
        correlation.entry("continuity_id").or_insert(json!(ctx.lineage_id)); // the id the delegating parent knows
        ctx.call("mailbox/mailbox.send", json!({"continuity_id": target, "message": {"id": out_id, "from": format!("continuity:{}", ctx.cid), "to": target,
            "kind": "continuity", "content": pilot_message["content"], "correlation": correlation}}))?;
    }
    Ok(())
}

// =============================================================================
// MCP tools of a Matter pilot (substrate/mcp.rs)
