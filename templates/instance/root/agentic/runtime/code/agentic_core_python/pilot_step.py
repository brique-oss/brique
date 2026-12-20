from __future__ import annotations
from typing import Dict, Any, List, Optional
from substrate import continuity_store, inference_window, mcp
from substrate.port import BriquePort, resolve_params
from substrate.errors import ConfigurationError
from substrate.cognitive_request import build_request
from pilot_activate import (Ctx, owned_context, _capacity_step, _prepare_model, _mcp_tools, _perceive_memories,
    _record_perception, _project, cognitive_section, _infer_valid, _used_intention_ids, _record_context_tokens,
    _record_tool_turn, declare_families, _record_decision, _complete_group, _apply_mcp, _apply)

CAP = "pilot.step"

# <brique:import name="/root/agentic/cognition/request.compose" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/cognition/inference.decide" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/memory/memory.evocation.perceive" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/memory/memory.evocation.record" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/decision/decision.apply" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/continuity/continuity.project" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="pilot.step">
# <brique:section id="#root">
async def pilot_step(runtime, params):
    params = await resolve_params(params)
    ctx = await owned_context(BriquePort(runtime, CAP, from_context="runtime"), params)
    ctx.cognitive_vocabulary = params.get("cognitive_vocabulary")
    ctx.cognitive_unavailable = params.get("cognitive_unavailable")
    ctx.cognitive_instances = params.get("cognitive_instances")
    ctx.disposition = params.get("disposition")
    ctx.mcp_projection = params.get("mcp_projection")
    if params.get("disposition_error"):
        ctx.disposition_error = ConfigurationError(str(params["disposition_error"]))
    role = inference_window.enter_loop(ctx.cid)
    try:
        result = await step(ctx, params["message_id"], params.get("stimulus"), params.get("group"), params.get("absorbed_now"))
        return {**result, "pilot": ctx.pilot, "refusals": ctx.refusals, "absorbed": ctx.absorbed,
                "mcp_projection": ctx.mcp_projection, "measured_tokens": ctx.measured_tokens,
                "measured_estimated": ctx.measured_estimated, "measured_detail": ctx.measured_detail,
                "last_finish": ctx.last_finish, "last_tool_output": ctx.last_tool_output}
    finally:
        inference_window.leave_loop(role)
# </brique:capacity>

async def step(ctx: Ctx, message_id: str, stimulus: Optional[Dict[str, Any]], group: Optional[Dict[str, Any]],
                      absorbed: Optional[List[str]] = None) -> Dict[str, Any]:
    """One inference of the chain of the current message, and the application of its decision."""
    port, cid, ids = ctx.port, ctx.cid, ctx.ids
    # <brique:section id="#prepare_context">
    continuity = (await port.matter_read(ids.continuity)).content                    # the header
    journal = await continuity_store.get(port, cid)                                   # the in-memory continuity
    current = journal.message(message_id)

    if ctx.capacity_ref is not None:
        return await _capacity_step(ctx, continuity, current, stimulus, group)
    if ctx.disposition_error is not None:
        raise ctx.disposition_error          # an explicit disposition that cannot be composed: no inference, the treatment fails (prompt_composition)
    await _prepare_model(ctx, journal)

    # --- #cognition: projection, context, inference, validation (one correction at most) -------
    # The inference window: from the reading of the journal to the writing of the decision nothing else enters the continuity and no other
    # inference runs for it; the request of a user that opened it for this run is taken over here. Applying the effects is outside it.
    # <brique:section id="#cognition">
    tools = await _mcp_tools(ctx)          # outside the window: the gateway may take seconds to list a server
    dynamic_asked = bool(stimulus and stimulus.get("kind") == "projection" and stimulus.get("projection_view"))
    perceived = None if dynamic_asked else await _perceive_memories(ctx, journal)    # outside the window too: it searches and reads
    async with inference_window.hold(ctx.cid, adopt=[message_id] + list(absorbed or []), yielding=ctx.port.yielding):
        await _record_perception(ctx, perceived)          # #evocation/#record: before the projection, so the evocation is the last line of the view
        dynamic = stimulus.get("projection_view") if stimulus and stimulus.get("kind") == "projection" else None
        # <brique:section id="#projection">
        view = dynamic or await _project(ctx, {}, "merge", None)
        request = build_request(ctx.pilot, continuity, view, current, stimulus, user_messages=absorbed, tools=tools, disposition=ctx.disposition,
                                mcp_unavailable=(ctx.mcp_projection or {}).get("unavailable") or None,
                                cognitive=cognitive_section(ctx.cognitive_vocabulary, ctx.cognitive_unavailable, ctx.cognitive_instances))       # the model never sees the pressure of the context: compacting is a measured threshold, so code
        output, said = await _infer_valid(ctx, request, await _used_intention_ids(ctx))
        if output == mcp.TOOL_TURN:
            await _record_context_tokens(ctx, message_id)
            turn = await _record_tool_turn(ctx, message_id, said)
        else:
            output = declare_families(ctx.pilot, output)
            await _record_context_tokens(ctx, message_id)
            await _record_decision(ctx, message_id, said)

    # the active_wait_result was consumed by this inference: its group completes before the decision applies
    if group is not None:
        await _complete_group(ctx, group["id"], consume=group.get("received", []))

    # --- #apply_decision ------------------------------------------------------------------
    if output == mcp.TOOL_TURN:
        return await _apply_mcp(ctx, turn)
    return await _apply(ctx, continuity, output)
