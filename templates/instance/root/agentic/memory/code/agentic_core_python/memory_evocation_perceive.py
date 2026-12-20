from __future__ import annotations
from typing import Dict, Any, Optional
from substrate import continuity_store, evocation
from substrate.errors import AgenticError
from substrate.port import BriquePort, resolve_params
from pilot_activate import Ctx, owned_context

CAP = "memory.evocation.perceive"

# <brique:import name="/root/agentic/memory/memory.perceive" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="memory.evocation.perceive">
# <brique:section id="#root">
async def memory_evocation_perceive(runtime, params):
    params = await resolve_params(params)
    ctx = await owned_context(BriquePort(runtime, CAP, from_context="memory"), params)
    return {"perceived": await perceive(ctx, await continuity_store.get(ctx.port, ctx.cid))}
# </brique:capacity>

async def perceive(ctx: Ctx, journal) -> Optional[Dict[str, Any]]:
    """#evocation/#capture and #perceive: the encounters since the previous perception, and the memories they evoke. None when the pilot has no
    automatic evocation or the new lines record no encounter; {"failed": reason} when the perception failed (its encounters stay for the next one)."""
    config = evocation.settings(ctx.pilot)
    if config is None:
        return None
    # <brique:section id="#capture">
    # <brique:section id="#marker">
    through = journal.line_count
    lines = [m for m in journal.thread() if m["seq"] > journal.memory_seq]
    try:
        # Sub-section entry points are in substrate/evocation.py.
        return await evocation.perceive(ctx.port, config, lines, journal.thread(), through)
    except AgenticError as exc:
        return {"failed": exc.reason, "message": exc.message}
