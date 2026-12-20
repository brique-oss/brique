from __future__ import annotations
from typing import Dict, Any, Optional
from substrate.journal import append_trace
from substrate.port import BriquePort, resolve_params
from pilot_activate import Ctx, owned_context

CAP = "memory.evocation.record"

# <brique:capacity name="memory.evocation.record">
# <brique:section id="#root">
async def memory_evocation_record(runtime, params):
    params = await resolve_params(params)
    ctx = await owned_context(BriquePort(runtime, CAP, from_context="memory"), params)
    await record(ctx, params.get("perceived"))
    return {}
# </brique:capacity>

async def record(ctx: Ctx, perceived: Optional[Dict[str, Any]]) -> None:
    """#evocation/#record: one memory_evocation line when memories were evoked, else an event that keeps the point reached outside the thread of
    the model; a failure is an event and moves no marker. A perception never stops the treatment (section 37)."""
    if perceived is None:
        return
    if "failed" in perceived:
        await append_trace(ctx.port, ctx.cid, "event", {"event": "memory_perception_failed", "reason": perceived["failed"], "message": perceived["message"]})
    elif perceived["memories"]:
        await append_trace(ctx.port, ctx.cid, "memory_evocation", perceived, sender="agentic_core")
    else:
        await append_trace(ctx.port, ctx.cid, "event", {"event": "memory_perceived", "through_seq": perceived["through_seq"]})
