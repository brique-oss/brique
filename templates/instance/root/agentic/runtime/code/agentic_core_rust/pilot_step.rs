use brique_wrapper::{json, Map, Value};
use crate::mailbox_read::obj;
use crate::pilot_activate::{Ctx, owned_context, capacity_step, prepare_model, mcp_tools, perceive_memories, record_perception,
    project, cognitive_of, infer_valid, used_intention_ids, record_context_tokens, record_tool_turn, declare_families,
    record_decision, complete_group, apply_mcp, apply};
use crate::request_compose::build_request;
use crate::substrate::errors::{Fault, Res};
use crate::substrate::port::Port;
use crate::substrate::{continuity_store, inference_window, mcp, py};

pub const CAP: &str = "pilot.step";

// <brique:import name="/root/agentic/cognition/request.compose" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/cognition/inference.decide" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/memory/memory.evocation.perceive" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/memory/memory.evocation.record" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/decision/decision.apply" signature="capacity" resolution="wrapper_internal">
// <brique:import name="/root/agentic/continuity/continuity.project" signature="capacity" resolution="wrapper_internal">
// <brique:capacity name="pilot.step">
// <brique:section id="#root">
pub fn run(port: &dyn Port, params: &Value) -> Res<Map<String, Value>> {
    let mut ctx = owned_context(port, params)?;
    ctx.cognitive_vocabulary = params.get("cognitive_vocabulary").filter(|v| !v.is_null()).cloned();
    ctx.cognitive_unavailable = params["cognitive_unavailable"].as_str().map(str::to_string);
    if let Some(instances) = params.get("cognitive_instances").filter(|v| v.is_object()) {
        ctx.cognitive_instances = Some((py::list(instances.get("connected")).iter().map(py::str_of).collect(), py::obj(instances.get("not_connected"))));
    }
    ctx.disposition = params["disposition"].as_str().map(str::to_string);
    ctx.mcp_projection = params.get("mcp_projection").filter(|v| !v.is_null()).cloned();
    if let Some(error) = params["disposition_error"].as_str() {
        ctx.disposition_error = Some(Fault::new("ConfigurationError", error, Map::new()));
    }
    let role = inference_window::enter_loop(&ctx.cid);
    let result = step(&mut ctx, &params["message_id"], params.get("stimulus").filter(|v| !v.is_null()).cloned(),
        params.get("group").filter(|v| !v.is_null()).cloned(), &py::list(params.get("absorbed_now")));
    inference_window::leave_loop(role);
    let mut result = obj(result?);
    result.extend(obj(json!({"pilot": ctx.pilot, "refusals": ctx.refusals, "absorbed": ctx.absorbed,
        "mcp_projection": ctx.mcp_projection, "measured_tokens": ctx.measured_tokens,
        "measured_estimated": ctx.measured_estimated, "measured_detail": ctx.measured_detail, "last_finish": ctx.last_finish,
        "last_tool_output": ctx.last_tool_output})));
    Ok(result)
}
// </brique:capacity>

/// One inference of the chain of the current message, and the application of its decision.
pub(crate) fn step(ctx: &mut Ctx, message_id: &Value, stimulus: Option<Value>, group: Option<Value>, absorbed: &[Value]) -> Res<Value> {
    // <brique:section id="#prepare_context">
    let continuity = ctx.port.matter_read(&ctx.ids.continuity, None)?.content;
    let journal = continuity_store::get(ctx.port, &ctx.cid)?;
    let current = continuity_store::lock(&journal).message(&py::str_of(message_id));
    if ctx.capacity_ref.is_some() {
        return capacity_step(ctx, &continuity, current.as_ref(), stimulus.as_ref(), group.as_ref());
    }
    if let Some(f) = &ctx.disposition_error {
        return Err(f.clone()); // an explicit disposition that cannot be composed: no inference, the treatment fails (prompt_composition)
    }
    prepare_model(ctx, &journal)?;
    // --- #cognition: projection, context, inference, validation (one correction at most), inside the inference window -------
    // <brique:section id="#cognition">
    let tools = mcp_tools(ctx)?; // outside the window: the gateway may take seconds to list a server
    let dynamic_asked = stimulus.as_ref().is_some_and(|s| s.get("kind").and_then(Value::as_str) == Some("projection") && py::truthy(s.get("projection_view")));
    let perceived = if dynamic_asked { None } else { perceive_memories(ctx)? }; // outside the window too: it searches and reads
    let mut adopt = vec![py::str_of(message_id)];
    adopt.extend(absorbed.iter().map(py::str_of));
    let (output, turn) = {
        let port = ctx.port;
        let yielding = || port.yielding();
        let _window = inference_window::hold(&ctx.cid, &adopt, Some(&yielding));
        record_perception(ctx, perceived.as_ref())?; // before the projection, so the evocation is the last line of the view
        let dynamic = stimulus
            .as_ref()
            .filter(|s| s.get("kind").and_then(Value::as_str) == Some("projection"))
            .and_then(|s| s.get("projection_view").cloned())
            .filter(|v| py::truthy(Some(v)));
        // <brique:section id="#projection">
        let view = match dynamic {
            Some(v) => v,
            None => Value::Object(project(ctx, &json!({}), "merge", &Value::Null)?),
        };
        let unavailable = ctx.mcp_projection.as_ref().map(|p| py::list(p.get("unavailable"))).filter(|u| !u.is_empty());
        let request = build_request(
            &ctx.pilot,
            &continuity,
            &view,
            current.as_ref(),
            stimulus.as_ref(),
            None,
            absorbed,
            tools.as_deref(),
            None,
            unavailable.as_deref(),
            cognitive_of(ctx).as_deref(),
            ctx.disposition.as_deref(),
        )?;
        let used = used_intention_ids(ctx)?;
        let (output, said) = infer_valid(ctx, &request, &used)?;
        if output == json!(mcp::TOOL_TURN) {
            record_context_tokens(ctx, message_id)?;
            let turn = record_tool_turn(ctx, message_id, &said)?;
            (output, Some(turn))
        } else {
            let output = declare_families(&ctx.pilot, output);
            record_context_tokens(ctx, message_id)?;
            record_decision(ctx, message_id, &said)?;
            (output, None)
        }
    };
    // the active_wait_result was consumed by this inference: its group completes before the decision applies
    if let Some(g) = &group {
        complete_group(ctx, &g["id"], &py::list(g.get("received")))?;
    }
    // --- #apply_decision ------------------------------------------------------------------
    match turn {
        Some(turn) => apply_mcp(ctx, &turn),
        None => apply(ctx, &output),
    }
}
