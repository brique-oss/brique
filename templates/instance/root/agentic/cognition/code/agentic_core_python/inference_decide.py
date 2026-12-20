from __future__ import annotations

import copy
import json
from typing import Dict, Any, Optional
from substrate import mcp, remote
from substrate.errors import InvalidRequest
from substrate.journal import append_trace, usage_detail
from substrate.pressure import estimate_tokens
from substrate.schemas import extract_json, decode_provider_output
from substrate.port import BriquePort, resolve_params
from pilot_activate import Ctx, owned_context, _window_of, _normalize_decision, _validate_decision, _trace_repairs, _what_the_model_wrote

CAP = "inference.decide"

# <brique:import name="/root/agentic/decision/decision.normalize" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/decision/decision.validate" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="inference.decide">
# <brique:section id="#root">
async def inference_decide(runtime, params):
    params = await resolve_params(params)
    ctx = await owned_context(BriquePort(runtime, CAP, from_context="cognition"), params)
    async with ctx.port.keepalive():
        output, said = await infer_valid(ctx, params["request"], set(params.get("used_intention_ids") or []))
    return {"output": output, "said": said, "measured_tokens": ctx.measured_tokens, "measured_estimated": ctx.measured_estimated,
            "measured_detail": ctx.measured_detail, "last_finish": ctx.last_finish, "last_tool_output": ctx.last_tool_output}
# </brique:capacity>

async def infer(ctx: Ctx, request: Dict[str, Any]) -> Any:
    """#extract_pilot_output: the structured answer of the provider, back to the canonical pilot_output."""
    # <brique:section id="#infer">
    payload = await ctx.port.call_capacity("/root/llm/infer", {"request": request, "provider": request.get("provider")})
    reported = ((payload.get("response") or {}).get("usage") or {}).get("input_tokens")
    # the provider reports the exact size of the context it received; an estimation stands in until it does
    ctx.measured_estimated = not (isinstance(reported, int) and reported > 0)
    measured = [request["messages"], request["tools"]] if request.get("tools") else request["messages"]      # the tools are part of the context
    ctx.measured_tokens = estimate_tokens(measured) if ctx.measured_estimated else reported
    response = payload.get("response") or {}
    ctx.last_finish = response.get("finish_reason") if isinstance(response.get("finish_reason"), str) else None
    ctx.measured_detail = {} if ctx.measured_estimated else usage_detail(response.get("usage") or {}, response, _window_of(ctx))
    # <brique:section id="#extract_pilot_output">
    output = response.get("output") or {}
    ctx.last_tool_output = output if output.get("tool_calls") else None      # a native tool turn: no pilot_output to read
    content = output.get("content")
    if isinstance(content, str):
        content = extract_json(content)
    if isinstance(content, dict):
        content = decode_provider_output("pilot_output", content)
    return content


async def infer_valid(ctx: Ctx, request: Dict[str, Any], used_ids: Optional[set] = None):
    """(the validated output, the output as the model wrote it with its free values decoded)."""
    answer = await infer(ctx, request)
    if ctx.last_tool_output is not None:
        return mcp.TOOL_TURN, ctx.last_tool_output          # the model called tools: a decision of its own kind, never validated as a pilot_output
    # <brique:section id="#validation">
    normalized = await _normalize_decision(ctx, ctx.pilot, answer, used_ids)
    first = normalized["output"]
    # <brique:section id="#trace_repairs">
    await _trace_repairs(ctx, normalized["repairs"])
    try:
        # <brique:section id="#settle_validation">
        return await _validate_decision(ctx, first, used_ids, remote.addresses(ctx.pilot)), first
    except InvalidRequest as exc:
        # <brique:section id="#correct_if_invalid">
        await append_trace(ctx.port, ctx.cid, "error", {"event": "validation_error", "errors": exc.details.get("errors", [exc.message]),
                                                        **_what_the_model_wrote(ctx, first)})
        corrected_request = copy.deepcopy(request)
        corrected_request["messages"].append({"role": "assistant", "content": json.dumps(first, ensure_ascii=False) if not isinstance(first, str) else first})
        corrected_request["messages"].append({"role": "user", "content": json.dumps({"validation_error": exc.details.get("errors", [exc.message])}, ensure_ascii=False)})
        # <brique:section id="#extract_pilot_output">
        answer = await infer(ctx, corrected_request)
        if ctx.last_tool_output is not None:
            return mcp.TOOL_TURN, ctx.last_tool_output
        # <brique:section id="#validate_corrected">
        normalized = await _normalize_decision(ctx, ctx.pilot, answer, used_ids)
        second = normalized["output"]
        await _trace_repairs(ctx, normalized["repairs"])
        try:
            return await _validate_decision(ctx, second, used_ids, remote.addresses(ctx.pilot)), second
        except InvalidRequest as exc2:
            raise InvalidRequest("the pilot output stays invalid after its single correction: " + exc2.message, details=exc2.details) from exc2
