from __future__ import annotations

from typing import Dict, Any, List, Optional
from substrate import mcp, inference_window, continuity_store, liveness
from substrate.errors import AgenticError, ConfigurationError, NotFound, Refused
from substrate.cas import update_matter
from substrate.states import find_entry
from substrate.journal import append_trace
from substrate.ids import CONTEXT
from substrate.port import BriquePort, resolve_params
from pilot_activate import (Ctx, owned_context, MAX_CYCLES, chain_limit, _recover, _reload_pilot, _acquire, _complete_group,
    _compaction_required, _compact, _wait_result, _wait_for_resumption, _chain_step)

CAP = "pilot.run"

# <brique:import name="/root/agentic/runtime/control.drain" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/runtime/pilot.step" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/mailbox/mailbox.read" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/mailbox/mailbox.ack" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/mailbox/mailbox.release" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="pilot.run">
# <brique:section id="#root">
async def pilot_run(runtime, params):
    params = await resolve_params(params)
    ctx = await owned_context(BriquePort(runtime, CAP, from_context="runtime"), params)
    ctx.cognitive_vocabulary = params.get("cognitive_vocabulary")
    ctx.cognitive_unavailable = params.get("cognitive_unavailable")
    ctx.cognitive_instances = params.get("cognitive_instances")
    ctx.disposition = params.get("disposition")
    if params.get("disposition_error"):
        ctx.disposition_error = ConfigurationError(str(params["disposition_error"]))
    role = inference_window.enter_loop(ctx.cid)
    try:
        async with ctx.port.keepalive():
            return {"status": await drive(ctx, recovered=bool(params.get("recovered")))}
    finally:
        inference_window.leave_loop(role)
# </brique:capacity>

async def drive(ctx: Ctx, *, recovered: bool) -> str:
    port, cid, ids = ctx.port, ctx.cid, ctx.ids
    stimulus: Optional[Dict[str, Any]] = None
    steps: Dict[str, int] = {}
    max_steps = chain_limit(ctx.pilot)
    if recovered:
        stimulus = await _recover(ctx)
    for _ in range(MAX_CYCLES):
        # --- #safe_point_controls ---------------------------------------------------
        verdict = await _controls(ctx)
        if verdict in ("deleted", "suspended"):
            return verdict
        if verdict == "changed":
            await _reload_pilot(ctx)
            max_steps = chain_limit(ctx.pilot)
        rt = (await port.matter_read(ids.runtime)).content
        if rt.get("run_id") != ctx.run_id:
            return rt["status"]            # ownership was lost

        # --- #compact: at the safe point (no message in progress, no wait group), when the context is too full
        if rt.get("current_message_id") is None and not rt["active_wait_groups"] \
                and not ctx.compaction_failed and await _compaction_required(ctx, rt):
            if await _compact(ctx) == "archived":
                return "archived"

        # --- #select_work: satisfied wait groups first, then the chain in progress, then new work
        # <brique:section id="#select_work">
        group = next((g for g in rt["active_wait_groups"] if g["status"] == "satisfied"), None)
        message_id = rt.get("current_message_id")
        # --- #absorb: a user message that arrived while a chain is in progress joins that chain (a pilot_definition only)
        absorbed_now: List[str] = []
        if message_id is not None and ctx.capacity_ref is None and not mcp.tool_turn_open(rt["active_wait_groups"]):
            absorbed_now = await _absorb(ctx)
            if absorbed_now:
                steps.pop(message_id, None)                  # a new demand renews the allowance of inferences of the chain
        if message_id is None:
            # <brique:section id="#read_normal">
            got = await port.call_capacity(f"{CONTEXT}/mailbox/mailbox.read", {"continuity_id": cid, "run_id": ctx.run_id, "priority": "normal"})
            message_id = got.get("message_id")
            if message_id is None:
                outcome = await _settle(ctx)
                if outcome == "continue":
                    continue
                return outcome
            await _set_current_message(ctx, message_id)
        # <brique:section id="#resume">
        # <brique:section id="#wait_resume">
        if group is not None:
            stimulus = _wait_result(group)
        elif stimulus is None and not absorbed_now and any(g["status"] == "waiting" for g in rt["active_wait_groups"]):
            if await _wait_for_resumption(ctx) == "lost":
                return "waiting"
            continue

        steps[message_id] = steps.get(message_id, 0) + 1
        try:
            if steps[message_id] > max_steps:
                raise AgenticError(f"the cognitive chain of message {message_id} exceeded {max_steps} inferences")
            done = await _chain_step(ctx, message_id, stimulus, group, absorbed_now)
        except Exception as exc:           # any error of the step, typed or not (review J1-01, as in Rust)
            if isinstance(exc, NotFound) and not await port.matter_exists(ids.continuity):
                raise                      # the continuity vanished under the run: continuity.delete
            outcome = await _fail(ctx, message_id, exc)       # anything else that was not found (a provider, a capacity) is a failure of the treatment
            if outcome in ("retry", "parked"):
                steps.pop(message_id, None)                    # each attempt has its own bound of inferences
                continue                                       # tried again at once, up to the third failure; then parked, and the messages after it go on
            return outcome
        stimulus = done.get("stimulus")
        if done["state"] == "waiting":
            if await _wait_for_resumption(ctx) == "lost":
                return "waiting"
        elif done["state"] == "complete":
            # <brique:section id="#complete">
            await _complete(ctx, message_id)
            stimulus = None
        elif done["state"] == "archived":
            await _set_current_message(ctx, None)
            await _publish_idle(ctx)
            return "archived"
    raise AgenticError("cognitive loop exceeded its cycle bound")

async def _absorb(ctx: Ctx) -> List[str]:
    """Claim the user messages that wait while a chain is in progress, in arrival order. They are not made the current message."""
    got: List[str] = []
    while True:
        read = await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.read", {"continuity_id": ctx.cid, "run_id": ctx.run_id, "priority": "normal", "kind": "user"})
        message_id = read.get("message_id")
        if message_id is None:
            return got
        got.append(message_id)
        ctx.absorbed.append(message_id)


async def _release_absorbed(ctx: Ctx) -> None:
    """The chain does not end normally (failure, succession): the absorbed messages go back in the queue, to be taken again."""
    for message_id in ctx.absorbed:
        entry = find_entry((await ctx.port.matter_read(ctx.ids.mailbox)).content["entries"], message_id)
        if entry is not None and entry["status"] == "claimed" and entry.get("claimed_by") == ctx.run_id:
            await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.release", {"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run_id})
    ctx.absorbed = []


async def _user_waiting(ctx: Ctx, mailbox_state: Dict[str, Any]) -> bool:
    """Is a user message waiting in the queue? The entries do not carry the kind of their message: it is read in the journal."""
    pending = [e["message_id"] for e in mailbox_state["entries"] if e["status"] == "pending" and e["priority"] == "normal"]
    if not pending:
        return False
    journal = await continuity_store.get(ctx.port, ctx.cid)
    return any(journal.kind_of(mid) == "user" for mid in pending)


async def _controls(ctx: Ctx) -> str:
    result = await ctx.port.call_capacity("/root/agentic/runtime/control.drain", {"continuity_id": ctx.cid, "run_id": ctx.run_id})
    return result["status"]


async def _set_current_message(ctx: Ctx, message_id: Optional[str]) -> None:
    def compute(f):
        if f.get("run_id") != ctx.run_id:
            raise Refused("the run no longer owns the continuity")
        if f.get("current_message_id") == message_id:
            return None, None
        f["current_message_id"] = message_id
        return f, None
    await update_matter(ctx.port, ctx.ids.runtime, compute, continuity_id=ctx.cid, schema="runtime")


async def _complete(ctx: Ctx, message_id: str) -> None:
    ctx.refusals = 0
    # <brique:section id="#ack">
    await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.ack", {"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run_id})
    for absorbed in ctx.absorbed:                    # the messages the chain absorbed end with it
        try:
            await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.ack", {"continuity_id": ctx.cid, "message_id": absorbed, "run_id": ctx.run_id})
        except (NotFound, Refused):
            pass
    ctx.absorbed = []
    await _set_current_message(ctx, None)


async def _fail(ctx: Ctx, message_id: str, exc: Exception) -> str:
    """The current treatment fails explicitly: error recorded, claim released with one more attempt (effects are never rolled back).
    "retry": the message is back in the queue with attempts left, and the run goes on (it takes the oldest pending message, this one again);
    "parked": the third failure, the message leaves the queue; "idle": nothing could be released, the run ends."""
    ctx.refusals = 0
    await _release_absorbed(ctx)
    await append_trace(ctx.port, ctx.cid, "error", {"event": "treatment_failed", "message_id": message_id, "error": str(exc)})
    entry = find_entry((await ctx.port.matter_read(ctx.ids.mailbox)).content["entries"], message_id)
    released: Dict[str, Any] = {}
    if entry is not None and entry["status"] == "claimed" and entry.get("claimed_by") == ctx.run_id:
        # <brique:section id="#release">
        released = await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.release", {"continuity_id": ctx.cid, "message_id": message_id, "run_id": ctx.run_id, "failed": True})
    await _set_current_message(ctx, None)
    if released.get("parked"):
        await append_trace(ctx.port, ctx.cid, "error", {"event": "message_parked", "message_id": message_id, "attempts": released.get("attempts")})
        await _abandon_wait_groups(ctx, message_id)
        return "parked"
    if released.get("attempts"):
        return "retry"                                         # counted and back in the queue: the run keeps its ownership and goes on
    await _publish_idle(ctx)
    return "idle"


async def _abandon_wait_groups(ctx: Ctx, message_id: str) -> None:
    """The message is parked: the groups of its chain are closed with it, and the answers they captured are acknowledged, so that no later
    message finds them as its own stimulus and no answer stays claimed by a run that ends."""
    groups = (await ctx.port.matter_read(ctx.ids.runtime)).content.get("active_wait_groups") or []
    if not groups:
        return
    await append_trace(ctx.port, ctx.cid, "event", {"event": "wait_groups_abandoned", "message_id": message_id, "wait_group_ids": [g["id"] for g in groups]})
    for group in groups:
        await _complete_group(ctx, group["id"], consume=group.get("received", []))


async def _publish_idle(ctx: Ctx) -> bool:
    def compute(f):
        if f.get("run_id") != ctx.run_id:
            return None, False
        f.update(status="idle", run_id=None, current_message_id=None)
        return f, True
    return await update_matter(ctx.port, ctx.ids.runtime, compute, continuity_id=ctx.cid, schema="runtime")


# <brique:section id="#settle">
async def _settle(ctx: Ctx) -> str:
    """Release-and-recheck: publish idle (guarded), then re-read; re-acquire if work appeared meanwhile."""
    port, cid, ids = ctx.port, ctx.cid, ctx.ids
    if not await _publish_idle(ctx):
        return "idle"
    liveness.drop_live(cid, ctx.run_id)
    # one request for both, read in this order (mailbox, then runtime): an entry that lands after the mailbox read finds the runtime idle
    # and wakes the continuity itself, so no wake is lost
    mbx_view, rt_view = await port.matter_read_many([ids.mailbox, ids.runtime])
    mbx, rt = mbx_view.content, rt_view.content
    journal = await continuity_store.get(port, cid)
    pending = any(e["status"] == "pending" and journal.has(e["message_id"]) for e in mbx["entries"])
    if rt["status"] == "idle" and pending:
        ctx.run_id = None
        acquired, _ = await _acquire(ctx)
        if acquired:
            liveness.mark_live(cid, ctx.run_id)
            return "continue"
    return "idle"
