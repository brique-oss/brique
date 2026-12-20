from __future__ import annotations

import asyncio
import copy
import json
from typing import Any, Dict, List, Optional, Tuple

from substrate import continuity_store, inference_window, liveness
from substrate import mcp
from substrate import evocation, memory, remote, requirement
from substrate import pilot_ref as pilot_refs
from substrate.cas import update_matter
from substrate.errors import AgenticError, ConfigurationError, ConsistencyError, IdentityConflict, InvalidRequest, NotFound, Refused
from substrate.ids import CONTEXT, check_continuity_id, matter_ids, new_id, new_run_id
from substrate.settings import setting
from substrate.families import ENGINE_FAMILIES, family_of          # noqa: F401  (the table lives in substrate/families.py)
from substrate.kinds import EFFECT_KINDS
from substrate.journal import append_trace, measure_line, usage_detail
from substrate.locks import critical
from substrate.authority import own_authority_when_self_called
from substrate.port import BriquePort, resolve_params
from substrate.policy import context_refusal, policy_of, refusal
from substrate.pressure import estimate_tokens, pressure
from substrate.cognitive_request import build_request, _model_of, schema_style, output_guide
from substrate.schemas import decode_provider_output, extract_json, provider_schema, validate_value
from substrate.states import find_entry

CAP = "pilot.activate"
POLL_S = setting("POLL_S", 5.0, 0.05, "safety net while waiting: liveness.notify wakes the run first, re-reading the Matters each second would buy nothing")
AWAIT_TIMEOUT_S = setting("AWAIT_TIMEOUT_S", 600.0, 1.0, "bound of an awaited intention's Response")
MAX_CYCLES = 10_000        # hard stop against a runaway cognitive loop
MAX_REFUSALS = 3            # a pilot that asks this many times in a row for what its policy refuses fails its treatment
WAIT_TIMEOUT_S = setting("WAIT_TIMEOUT_S", 3600.0, 1.0, "how long a wait group waits for answers that never come; limits.wait_timeout_s lowers or raises it")
DELIVERY_ATTEMPTS = setting("DELIVERY_ATTEMPTS", 3, 1, "a Response that mailbox.send does not take is offered again this many times")
DELIVERY_BACKOFF_S = setting("DELIVERY_BACKOFF_S", 0.2, 0.0, "pause before a Response that mailbox.send did not take is offered again (doubled at each attempt)")
# EFFECT_KINDS (substrate.kinds): lines of the effects of a decision, facts of the journal, not part of its conversation
MAX_CHAIN_STEPS = setting("MAX_CHAIN_STEPS", 50, 1, "inferences allowed in the chain of ONE message (projection / failure resumptions included)")

_background: set = set()   # strong references to in-flight awaited invocations
_inflight: set = set()     # (continuity_id, intention_id) of awaited invocations alive in THIS process


# <brique:import name="/root/agentic/cognition/schema/user_message" signature="schema" resolution="wrapper_internal">
# <brique:import name="/root/agentic/continuity/continuity.project" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/continuity/continuity.succeed" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/decision/decision.normalize" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/decision/decision.validate" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/decision/schema/pilot_output" signature="schema" resolution="wrapper_internal">
# <brique:import name="/root/agentic/mailbox/mailbox.ack" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/mailbox/mailbox.read" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/mailbox/mailbox.release" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/mailbox/mailbox.send" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/prompt/prompt.compose" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/llm/infer" signature="capacity" resolution="engine_external">
# <brique:import name="/root/llm/infer.resolve" signature="capacity" resolution="engine_external">
# <brique:import name="/root/mcp/client/call" signature="capacity" resolution="engine_external">
# <brique:import name="/root/mcp/client/status" signature="capacity" resolution="engine_external">
# <brique:import name="/root/mcp/client/tools" signature="capacity" resolution="engine_external">
# <brique:import name="/root/vocabulary.query" signature="capacity" resolution="engine_external">

# <brique:import name="/root/agentic/runtime/pilot.run" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/runtime/pilot.step" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/cognition/vocabulary.collect" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/cognition/inference.decide" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/cognition/request.compose" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/memory/memory.evocation.perceive" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/memory/memory.evocation.record" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/decision/decision.apply" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="pilot.activate">
# <brique:section id="#root">
async def pilot_activate(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="runtime"), await resolve_params(params))      # a large parameter arrives as a transit reference
# </brique:capacity>


def chain_limit(pilot: Dict[str, Any]) -> int:
    """Inferences allowed for ONE message: the pilot may lower the default ceiling, never raise it."""
    value = (pilot.get("limits") or {}).get("max_inferences_per_message")
    if isinstance(value, int) and not isinstance(value, bool) and value > 0:
        return min(value, MAX_CHAIN_STEPS)
    return MAX_CHAIN_STEPS


VOCABULARY_QUERY, COGNITION_PATH = "/root/vocabulary.query", "cognition"
COGNITIVE_HEADER = "## Cognitive vocabulary\n"


class Ctx:
    def __init__(self, port, cid: str, ids, pilot: Dict[str, Any]) -> None:
        self.port, self.cid, self.ids, self.pilot = port, cid, ids, pilot
        self.run_id: Optional[str] = None
        self.lineage_id: str = cid               # the identifier a delegating parent knows
        self.measured_tokens: Optional[int] = None
        self.measured_estimated: bool = False
        self.measured_detail: Dict[str, Any] = {}
        self.last_finish: Optional[str] = None                  # why the provider stopped on its last answer (for the diagnosis of an invalid output)
        self.capacity_ref: Optional[Dict[str, Any]] = None      # set when a Capacity, not a pilot_definition, decides
        self.compaction_failed: bool = False
        self.refusals: int = 0                                  # outputs refused by the policy in a row, in the chain of the current message
        self.pilot_ref: Optional[Dict[str, Any]] = None         # the pilot_ref this run decides with
        self.absorbed: List[str] = []                           # user messages absorbed by the chain in progress, claimed until its end
        self.mcp_projection: Optional[Dict[str, Any]] = None    # the MCP tools offered to this run (substrate/mcp.py), pinned for the run
        self.last_tool_output: Optional[Dict[str, Any]] = None  # the output of the last inference when the model called native tools
        # the cognitive vocabulary of the world, collected once per effective activation and stable for all of it (never persisted):
        # a dict (possibly empty: nothing is qualified under objective.cognition yet), or None when it could not be read (then the reason)
        self.cognitive_vocabulary: Optional[Dict[str, Any]] = None
        self.cognitive_unavailable: Optional[str] = None
        self.cognitive_message: Optional[str] = None            # the message of the failure, for the journal
        self.cognitive_instances: Optional[Dict[str, Any]] = None   # with remote instances: connected and not_connected of the collection
        # the explicit initial disposition of a pilot_definition with prompt_matters, composed once per effective activation and after
        # set_pilot (prompt_composition): the text, or the configuration error that fails the first treatment before any inference
        self.disposition: Optional[str] = None
        self.disposition_error: Optional[ConfigurationError] = None



async def owned_context(port, params):
    if not port.called_by(f"{CONTEXT}/runtime", "pilot.activate"):
        raise Refused("the transformation requires the active pilot protocol")
    cid = check_continuity_id(params.get("continuity_id"))
    ids = matter_ids(cid)
    rt = (await port.matter_read(ids.runtime)).content
    if not params.get("run_id") or rt.get("run_id") != params["run_id"]:
        raise Refused("the run no longer owns the continuity")
    ctx = Ctx(port, cid, ids, params.get("pilot") or {})
    ctx.run_id = params["run_id"]
    ctx.pilot_ref = params.get("pilot_ref")
    ctx.capacity_ref = params.get("capacity_ref")
    ctx.lineage_id = params.get("lineage_id") or cid
    ctx.absorbed = list(params.get("absorbed") or [])
    ctx.refusals = params.get("refusals", 0)
    return ctx

# =============================================================================
async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """A wake answers at once; any other activation may last as long as the run it drives or waits for, so it
    acknowledges itself as long-running (`running`, then a heartbeat) before its single final answer."""
    own_authority_when_self_called()          # a run that agentic_core started itself acts with its own principal, not on a time-bound delegation
    if params.get("wake") is True:
        return await _run(port, params)
    async with port.keepalive():
        return await _run(port, params)


async def _run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    cid = check_continuity_id(params.get("continuity_id"))
    # <brique:section id="#resolve_state">
    ids = matter_ids(cid)

    # --- #resolve_state / #resolve_pilot ----------------------------------------------
    try:
        header, _mailbox, _runtime = await port.matter_read_many([ids.continuity, ids.mailbox, ids.runtime])     # one request for the three state Matters
        continuity = header.content
        await continuity_store.get(port, cid)
    except NotFound as exc:
        raise ConsistencyError("continuity, journal, mailbox or runtime is missing", details=exc.details) from exc
    # <brique:section id="#resolve_pilot">
    pilot, capacity_ref = await _resolve_pilot(port, continuity)
    ctx = Ctx(port, cid, ids, pilot)
    ctx.capacity_ref = capacity_ref
    ctx.pilot_ref = continuity["pilot_ref"]
    ctx.lineage_id = continuity.get("lineage_id") or cid
    if continuity.get("status") == "archived":      # read-only history: nothing is ever activated on it
        return {"continuity_id": cid, "run_id": None, "status": "archived", "current_message_id": None}

    # --- #ownership ---------------------------------------------------------------------
    # An activation is an ordinary awaited Capacity: when another live run owns the continuity it waits for that run
    # to end, then answers with the state the continuity is left in. A wake (the no-op activation mailbox.send
    # fires after each message) never waits: it answers at once.
    # <brique:section id="#ownership">
    wake = params.get("wake") is True
    deadline = asyncio.get_running_loop().time() + AWAIT_TIMEOUT_S
    while True:
        # <brique:section id="#acquire_or_resume">
        acquired, runtime_state = await _acquire(ctx)
        if acquired:
            break
        if wake or runtime_state.get("status") not in ("running", "waiting") or asyncio.get_running_loop().time() >= deadline:
            return _result(cid, runtime_state, runtime_state.get("run_id"))
        await liveness.wait_change(cid, POLL_S)
    liveness.mark_live(cid, ctx.run_id)
    status = "idle"
    role = inference_window.enter_loop(cid)          # the writes of this loop pass a window reserved for it; those of the tasks it spawns do not
    try:
        if ctx.capacity_ref is None:                 # #cognitive_vocabulary: after the acquisition, before the activity, once, for a pilot_definition
            await _collect_cognitive_vocabulary(ctx)
            # <brique:section id="#compose_disposition">
            await _compose_disposition(ctx)         # #compose_disposition: once per effective activation, kept for all of it
        status = await _drive(ctx, recovered=acquired == "recovered")
    except NotFound:
        status = "deleted"      # the continuity vanished under the run (continuity.delete)
    finally:
        inference_window.leave_loop(role)
        inference_window.clear(cid)                  # no reservation outlives the run: its requests become normal messages
        liveness.drop_live(cid, ctx.run_id)
    return {"continuity_id": cid, "run_id": ctx.run_id, "status": status, "current_message_id": None}


async def _resolve_pilot(port, continuity: Dict[str, Any]):
    """(pilot_definition content, Capacity reference) of what decides for the continuity now."""
    ref = continuity["pilot_ref"]
    if pilot_refs.is_capacity(ref):
        return {}, ref          # a Capacity pilot has no pilot_definition: its plan carries prompts, models and limits
    try:
        return (await port.matter_read(ref["matter_id"], ref.get("context"))).content, None
    except NotFound as exc:
        raise ConsistencyError("pilot_definition referenced by pilot_ref does not exist") from exc


async def _reload_pilot(ctx: Ctx) -> None:
    """A control (set_pilot) changed who decides: the next inference of this very run is the new pilot's, not the old one's."""
    continuity = (await ctx.port.matter_read(ctx.ids.continuity)).content
    if continuity["pilot_ref"] != ctx.pilot_ref:
        ctx.pilot, ctx.capacity_ref = await _resolve_pilot(ctx.port, continuity)
        ctx.pilot_ref = continuity["pilot_ref"]
        if ctx.capacity_ref is None and ctx.cognitive_vocabulary is None and ctx.cognitive_unavailable is None:
            await _collect_cognitive_vocabulary(ctx)    # a Capacity pilot gave way to a pilot_definition: its first collection of the activation
        await _compose_disposition(ctx)                 # the disposition of the new pilot, never the previous one's


async def _compose_disposition(ctx: Ctx) -> None:
    """#compose_disposition: the explicit disposition of a pilot_definition with prompt_matters, or nothing (legacy, Capacity pilot). A failure is
    kept, not raised: it fails the first treatment of the activation before any inference, and is never read as a deletion."""
    ctx.disposition, ctx.disposition_error = None, None
    if ctx.capacity_ref is not None or "prompt_matters" not in ctx.pilot:
        return
    try:
        params = {name: ctx.pilot[name] for name in ("prompt_matters", "prompt") if name in ctx.pilot}
        result = await ctx.port.call_capacity(f"{CONTEXT}/prompt/prompt.compose", params)
        ctx.disposition = result["disposition"]
    except ConfigurationError as exc:
        ctx.disposition_error = exc


async def _collect_cognitive_vocabulary(ctx: Ctx) -> None:
    from vocabulary_collect import collect
    await collect(ctx)

def cognitive_section(vocabulary: Optional[Dict[str, Any]], unavailable: Optional[str], instances: Optional[Dict[str, Any]] = None) -> Optional[str]:
    """The part of the system text that gives the cognitive vocabulary: serialized deterministically (sorted keys), so the same world gives
    the same text and the cached prefix holds; an unknown vocabulary is said to be unknown, never shown as empty. With remote instances
    (instances: connected, not_connected), it says which instances it is merged over and which are not connected."""
    if vocabulary is not None and instances:
        lines = ["Semantic paths and values present under objective.cognition, merged over the instances: " + ", ".join(instances["connected"]) + "."]
        if instances["not_connected"]:
            lines.append("Not connected: " + ", ".join(f"{i} ({r})" for i, r in instances["not_connected"].items()) + ".")
        return COGNITIVE_HEADER + "\n".join(lines) + "\n" + json.dumps(vocabulary, ensure_ascii=False, sort_keys=True)
    if vocabulary is not None:
        return COGNITIVE_HEADER + "Semantic paths and values present under objective.cognition:\n" + json.dumps(vocabulary, ensure_ascii=False, sort_keys=True)
    if unavailable is not None:
        return COGNITIVE_HEADER + f"The paths under objective.cognition could not be read for this activation ({unavailable}): they are unknown, not absent."
    return None


def _result(cid, rt, run_id):
    return {"continuity_id": cid, "run_id": run_id, "status": rt.get("status"), "current_message_id": rt.get("current_message_id")}


async def _acquire(ctx: Ctx):
    """idle -> running with a new run_id, in one runtime write guarded by expected_revision.

    A runtime that says running/waiting for a run that is not alive in this process is an orphan:
    it is taken over by a new run_id (the claims and waits stay in the durable state).
    """
    here = str(getattr(ctx.port, "wrapper_name", "") or "")
    new_id_ = new_run_id(here)
    asked: Dict[str, bool] = {}            # runs of another wrapper, and what it answered of them

    def compute(f):
        state = f["status"]
        if state == "idle":
            f.update(status="running", run_id=new_id_)
            return f, ("recovered" if (f.get("current_message_id") or f.get("active_wait_groups")) else "fresh")
        if state in ("running", "waiting") and not liveness.is_live(ctx.cid, f.get("run_id")):
            run_id, owner = f.get("run_id"), liveness.owner_of(f.get("run_id"))
            if owner and here and owner != here and run_id not in asked:
                return None, ("ask", run_id)       # held by another wrapper: asked outside the lock, then the write is made again
            if not asked.get(run_id, False):
                f.update(status="running", run_id=new_id_)
                return f, "recovered"
        return None, None      # suspended, or a live run already owns the continuity

    while True:
        async with critical(ctx.cid, yielding=ctx.port.yielding):
            mode = await update_matter(ctx.port, ctx.ids.runtime, compute, schema="runtime")
            if mode is None:
                return None, (await ctx.port.matter_read(ctx.ids.runtime)).content
            if not isinstance(mode, tuple):
                ctx.run_id = new_id_
                liveness.mark_live(ctx.cid, new_id_)     # inside the lock: a concurrent activation sees it alive
                return mode, {}
        asked[mode[1]] = await liveness.is_alive(ctx.port, ctx.cid, mode[1])     # never a call while the lock is held


# =============================================================================
async def _drive(ctx: Ctx, *, recovered: bool) -> str:
    from pilot_run import drive
    return await drive(ctx, recovered=recovered)

# -----------------------------------------------------------------------------
async def _release_absorbed(ctx):
    from pilot_run import _release_absorbed as transform
    return await transform(ctx)


async def _user_waiting(ctx, mailbox_state):
    from pilot_run import _user_waiting as transform
    return await transform(ctx, mailbox_state)


async def _set_current_message(ctx, message_id):
    from pilot_run import _set_current_message as transform
    return await transform(ctx, message_id)


async def _publish_idle(ctx):
    from pilot_run import _publish_idle as transform
    return await transform(ctx)


async def _complete(ctx, message_id):
    from pilot_run import _complete as transform
    return await transform(ctx, message_id)


async def _fail(ctx, message_id, exc):
    from pilot_run import _fail as transform
    return await transform(ctx, message_id, exc)



async def _wait_for_resumption(ctx: Ctx) -> str:
    """The run is waiting: runtime.status = waiting, and the same run resumes when a group is satisfied."""
    port, cid, ids = ctx.port, ctx.cid, ctx.ids

    def to_waiting(f):
        if f.get("run_id") != ctx.run_id:
            return None, "lost"
        if any(g["status"] == "satisfied" for g in f["active_wait_groups"]):
            return None, "go"
        if f["status"] == "waiting":
            return None, "waiting"
        if f["status"] != "running":
            return None, "lost"
        f["status"] = "waiting"
        return f, "waiting"
    state = await update_matter(port, ids.runtime, to_waiting, continuity_id=cid, schema="runtime")
    if state == "lost":
        return "lost"
    loop = asyncio.get_running_loop()
    waiting_since = loop.time()
    while state != "go":
        rt = (await port.matter_read(ids.runtime)).content
        if rt.get("run_id") != ctx.run_id:
            return "lost"
        if any(g["status"] == "satisfied" for g in rt["active_wait_groups"]):
            return "go"
        # A request may have reserved the window just before the tool wait was created.
        if mcp.tool_turn_open(rt["active_wait_groups"]):
            inference_window.clear(cid)
        mbx = (await port.matter_read(ids.mailbox)).content
        if any(e["status"] == "pending" and e["priority"] == "control" for e in mbx["entries"]):
            return "go"       # a control reached a safe point (the waiting state is one)
        if ctx.capacity_ref is None and not mcp.tool_turn_open(rt["active_wait_groups"]) and await _user_waiting(ctx, mbx):
            return "go"       # a user message joins the chain in progress; the wait groups stay open (never an open native tool turn: its results come first)
        if loop.time() - waiting_since >= wait_timeout_s(ctx):
            await _expire_waits(ctx, rt["active_wait_groups"])      # the answers that did not come become error answers: the wait ends
            waiting_since = loop.time()
            continue
        await liveness.wait_change(cid, POLL_S)
    return "go"


def wait_timeout_s(ctx: Ctx) -> float:
    limits = (ctx.capacity_ref if ctx.capacity_ref is not None else ctx.pilot).get("limits") or {}
    value = limits.get("wait_timeout_s")
    return float(value) if isinstance(value, (int, float)) and not isinstance(value, bool) and value > 0 else WAIT_TIMEOUT_S


async def _expire_waits(ctx: Ctx, groups: List[Dict[str, Any]]) -> None:
    """Every answer a waiting group still expects becomes an error answer (timeout), delivered like any other through mailbox.send.
    Its id differs from the real answer's: if the real one comes late, it enters the history as a late result of a resolved wait."""
    for group in groups:
        if group.get("status") != "waiting":
            continue
        received = {r.get("expected_ref") for r in group.get("received", [])}
        for item in group.get("expected", []):
            ref = item.get("ref")
            if ref in received:
                continue
            error = {"origin": "agentic_core", "code": "timeout", "message": "no answer came within the wait delay: the state of what was expected is unknown"}
            if item.get("type") == "intention":
                message = {"id": f"timeout_{ctx.cid}_{ref}", "from": "agentic_core", "to": ctx.cid, "kind": "capacity_response",
                           "content": {"response": {"status": "error", "error": error}, "unresolved": True}, "correlation": {"intention_id": ref}}
            else:
                message = {"id": f"timeout_{ctx.cid}_{ref}", "from": f"timeout:{ref}", "to": ctx.cid, "kind": "continuity",
                           "content": {"outcome": "error", "unresolved": True, "error": error}, "correlation": dict(item.get("correlation") or {})}
            try:
                await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.send", {"continuity_id": ctx.cid, "message": message})
            except (Refused, ConsistencyError):
                pass            # already delivered, or the real answer came first under the same id


# =============================================================================
async def _recover(ctx: Ctx) -> Optional[Dict[str, Any]]:
    """Takeover of an interrupted run: claims move to the new run, nothing already emitted is replayed."""
    port, cid, ids = ctx.port, ctx.cid, ctx.ids
    rt = (await port.matter_read(ids.runtime)).content
    message_id = rt.get("current_message_id")

    def transfer(f):
        # one run per continuity: any claim held by another run_id belongs to a dead run
        changed, open_ = False, False
        for entry in f["entries"]:
            if entry["status"] == "claimed" and entry.get("claimed_by") != ctx.run_id:
                if entry.get("priority") == "normal" and entry["message_id"] != message_id:
                    entry["status"] = "pending"            # claimed, never started (no current message) or absorbed by the chain: back in the queue
                    entry.pop("claimed_by", None)
                else:
                    entry["claimed_by"] = ctx.run_id
                changed = True
            if entry["message_id"] == message_id:
                open_ = True
        return (f if changed else None), open_
    still_open = await update_matter(port, ids.mailbox, transfer, continuity_id=cid, schema="mailbox")
    if message_id is None:
        return None
    if not still_open:
        await _set_current_message(ctx, None)
        return None
    if not rt["active_wait_groups"] and await _chain_ended(ctx, message_id):
        # the dead run wrote the last message of the chain and died before acknowledging: nothing is left to answer
        await append_trace(port, cid, "event", {"event": "run_recovered", "message_id": message_id, "already_answered": True})
        await port.call_capacity(f"{CONTEXT}/mailbox/mailbox.ack", {"continuity_id": cid, "message_id": message_id, "run_id": ctx.run_id})
        await _set_current_message(ctx, None)
        return None
    await append_trace(port, cid, "event", {"event": "run_recovered", "message_id": message_id})
    if any(g["status"] in ("waiting", "satisfied") for g in rt["active_wait_groups"]):
        await _resolve_lost_awaits(ctx, rt["active_wait_groups"])
        return None          # the durable wait state drives the resumption
    return {"kind": "recovery", "run_id": ctx.run_id, "message_id": message_id, "emitted": await _emitted_for(ctx, message_id),
            "note": "The previous run was interrupted. Emitted intentions are never replayed; decide from the actual state."}


async def _chain_ended(ctx: Ctx, message_id: str) -> bool:
    """Did the chain of this message end? Its last message (ends_chain) is in the journal, after the message, with the message as its cause."""
    journal = await continuity_store.get(ctx.port, ctx.cid)
    seq = journal.seq_of(message_id)
    if not seq:
        return False
    for line in await continuity_store.lines_after(ctx.port, ctx.cid, seq):
        content = line.get("content")
        if (line.get("kind") == "pilot" and isinstance(content, dict) and content.get("ends_chain") is True
                and (line.get("correlation") or {}).get("causation_id") == message_id):
            return True
    return False


async def _emitted_for(ctx: Ctx, message_id: str) -> List[Dict[str, Any]]:
    """What the journal knows of the chain of this message: each intention emitted since it, whether an answer was expected, whether one came."""
    thread = (await continuity_store.get(ctx.port, ctx.cid)).thread()
    since = next((m["seq"] for m in thread if m["id"] == message_id), 0)
    answered = {(m.get("correlation") or {}).get("intention_id") for m in thread if m["kind"] == "capacity_response"}
    return [{"id": m["content"].get("id"), "await_response": m["content"].get("await_response"), "answered": m["content"].get("id") in answered}
            for m in thread if m["kind"] == "capacity_intention" and m["seq"] > since and isinstance(m.get("content"), dict)]


async def _resolve_lost_awaits(ctx: Ctx, groups: List[Dict[str, Any]]) -> None:
    """An awaited invocation whose process is gone can never deliver its Response.

    The real state of that intention is unknown: it is never replayed, and the wait is not left hanging.
    The uncertainty is made explicit as an error Response, delivered through mailbox.send like any other.
    """
    for group in groups:
        if group.get("status") != "waiting":
            continue
        received = {r.get("expected_ref") for r in group.get("received", [])}
        for item in group.get("expected", []):
            if item.get("type") != "intention" or item.get("ref") in received:
                continue
            if (ctx.cid, item["ref"]) in _inflight:
                continue                       # still alive in this process: its Response will arrive
            if str(item["ref"]).startswith("mcp_"):
                known = await _mcp_status_answer(ctx, item["ref"])
                if known is not None:          # the gateway holds the terminal state of the call: that is its answer
                    try:
                        await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.send", {"continuity_id": ctx.cid, "message": build_response_message(
                            ctx.cid, {"id": item["ref"], "target_capacity": mcp.CALL_CAPACITY}, known)})
                    except (Refused, ConsistencyError):
                        pass
                    continue
            response = {"status": "error", "error": {"origin": "agentic_core", "code": "unresolved",
                                                      "message": "the state of this intention is unknown: its invocation was interrupted and is never replayed"}}
            message = build_response_message(ctx.cid, {"id": item["ref"], "target_capacity": "unknown"}, response)
            message["content"]["unresolved"] = True
            try:
                await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.send", {"continuity_id": ctx.cid, "message": message})
            except (Refused, ConsistencyError):
                pass            # already delivered, or the real answer came first under the same id


def _wait_result(group: Dict[str, Any]) -> Dict[str, Any]:
    """What the resumed cognition is told: that the wait ended and how many answers it holds. The answers themselves are in the
    conversation, each with the id of its intention; the group, its condition and the message ids are the machinery's business."""
    received = group.get("received", [])
    no_success = group["condition"] == "first_success" and received and all(r.get("outcome") == "error" for r in received)
    # the id of the group makes every resumption a different text: pilot.infer memoizes a step by the text of its prompt, and two waits that
    # ended alike (three answers of three) must never be taken for one
    return {"kind": "active_wait_result", "wait_group_id": group["id"], "outcome": "no_success" if no_success else "satisfied",
            "received": len(received), "expected": len(group.get("expected") or [])}


# =============================================================================



COMPACTION_GUIDE = "\n".join([
    "The context of this continuity is too full to go on. Write the synthesis that will be the first message of its successor.",
    "Answer with exactly one JSON object whose only used field is succession: { summary }.",
    "The summary must carry what is needed to continue without the history: the founding intention, what was decided and done,",
    "the facts and identifiers still relevant, what is waiting or pending, and what remains to do. Do not address the user.",
    "The runtime appends to your summary an exact ledger of the calls made (capacities, parameters, outcomes, identifiers of what was produced): do not copy it.",
    "Write what the ledger cannot say: where the work stands, what was decided and why, what is waiting and what remains to do.",
])


async def _record_context_tokens(ctx: Ctx, message_id: Optional[str]) -> None:
    """The size of the context of the last inference is a follow-up fact: an event line of the journal, not a state of runtime."""
    tokens = ctx.measured_tokens
    if tokens is None:
        return
    last = (await continuity_store.get(ctx.port, ctx.cid)).measure
    if last is not None and last.get("input_tokens") == tokens and last.get("message_id") == message_id:
        return
    await continuity_store.append(ctx.port, ctx.cid, [measure_line(ctx.cid, message_id, tokens, estimated=ctx.measured_estimated,
                                                                    detail=ctx.measured_detail)])


async def _last_tokens(ctx: Ctx) -> Optional[int]:
    """The last measured size of the context, read from the in-memory continuity."""
    last = (await continuity_store.get(ctx.port, ctx.cid)).measure
    return last.get("input_tokens") if last else None


async def _compaction_required(ctx: Ctx, rt: Dict[str, Any]) -> bool:
    level = pressure(ctx.pilot, await _last_tokens(ctx))
    if level is None or level["level"] != "required":
        return False
    mbx = (await ctx.port.matter_read(ctx.ids.mailbox)).content
    return any(e["status"] == "pending" and e["priority"] == "normal" for e in mbx["entries"])    # only when work is waiting


async def _compact(ctx: Ctx) -> str:
    """Inference of compaction at the safe point, then succession. Best effort: a failure leaves the continuity as it is."""
    port, cid, ids = ctx.port, ctx.cid, ctx.ids
    continuity = (await port.matter_read(ids.continuity)).content
    view = await _project(ctx, {}, "merge", None)
    # the compaction is one more turn of the conversation, the biggest one: the same system text, the same history and the same schema as
    # every other turn, so the provider reads them from its cache; only the last message differs, and says what is asked
    tools = (ctx.mcp_projection or {}).get("tools") or None
    if ctx.disposition_error is not None:            # no compaction with a disposition that cannot be composed: never the legacy frame instead
        await append_trace(port, cid, "error", {"event": "compaction_failed", "error": str(ctx.disposition_error)})
        ctx.compaction_failed = True
        return "failed"
    try:
        await _prepare_model(ctx, await continuity_store.get(port, cid))
        request = build_request(ctx.pilot, continuity, view, None, {"kind": "compaction", "instruction": COMPACTION_GUIDE},
                                tools=tools, tool_choice="none" if tools else None, disposition=ctx.disposition,
                                cognitive=cognitive_section(ctx.cognitive_vocabulary, ctx.cognitive_unavailable, ctx.cognitive_instances))
        answer = await _infer(ctx, request)
        summary = (answer.get("succession") or {}).get("summary") if isinstance(answer, dict) else None
        if not (isinstance(summary, (str, dict)) and summary):
            raise InvalidRequest("the compaction inference returned no summary")
        await _release_absorbed(ctx)
        await port.call_capacity(f"{CONTEXT}/continuity/continuity.succeed", {"continuity_id": cid, "summary": summary, "run_id": ctx.run_id})
    except (AgenticError, asyncio.TimeoutError) as exc:
        await append_trace(port, cid, "error", {"event": "compaction_failed", "error": str(exc)})
        ctx.compaction_failed = True          # not asked again by this run: the next cycle would pay the biggest request again for the same answer
        return "failed"
    await _publish_idle(ctx)
    return "archived"


async def _decide_succession(ctx: Ctx, succession: Dict[str, Any]) -> Dict[str, Any]:
    """The pilot decided to continue in a new continuity. The message in progress goes with it, so the successor answers it."""
    port, cid, ids = ctx.port, ctx.cid, ctx.ids
    rt = (await port.matter_read(ids.runtime)).content
    if rt["active_wait_groups"]:
        result = {"succeeded": [], "failed": "succession", "error": "a continuity with an active wait group cannot succeed", "remaining": []}
        await append_trace(port, cid, "error", {"event": "execution_error", **result})
        return {"state": "again", "stimulus": dict(result, kind="execution_result")}
    await _release_absorbed(ctx)
    current = rt.get("current_message_id")
    if current is not None:
        entry = find_entry((await port.matter_read(ids.mailbox)).content["entries"], current)
        if entry is not None and entry["status"] == "claimed" and entry.get("claimed_by") == ctx.run_id:
            await port.call_capacity(f"{CONTEXT}/mailbox/mailbox.release", {"continuity_id": cid, "message_id": current, "run_id": ctx.run_id})
    await port.call_capacity(f"{CONTEXT}/continuity/continuity.succeed", {"continuity_id": cid, "summary": succession["summary"], "run_id": ctx.run_id})
    return {"state": "archived", "stimulus": None}


async def _chain_step(ctx: Ctx, message_id: str, stimulus, group, absorbed=None):
    from pilot_step import step
    return await step(ctx, message_id, stimulus, group, absorbed)

async def _perceive_memories(ctx: Ctx, journal):
    from memory_evocation_perceive import perceive
    return await perceive(ctx, journal)


async def _record_perception(ctx: Ctx, perceived):
    from memory_evocation_record import record
    await record(ctx, perceived)

async def _capacity_step(ctx: Ctx, continuity: Dict[str, Any], current: Optional[Dict[str, Any]],
                         stimulus: Optional[Dict[str, Any]], group: Optional[Dict[str, Any]]) -> Dict[str, Any]:
    """The decision of a Capacity pilot: its plan runs in the engine, each prompt goes through pilot.infer.

    The plan is stateless and re-entrant: a resumption invokes it again with the stimulus. Its output is a pilot_output,
    validated and applied exactly as a pilot_definition's, without a correction inference: an invalid output is a defect of the plan.
    """
    ref = ctx.capacity_ref
    params: Dict[str, Any] = {"continuity_id": ctx.cid, "run_id": ctx.run_id, "message": current,
                              "max_inferences": pilot_refs.max_inferences(ref)}
    level = pressure({"limits": ref.get("limits")}, await _last_tokens(ctx))      # None without limits.context_tokens in the pilot_ref
    if level is not None and level["level"] != "none":
        params["context_pressure"] = level
    if stimulus is not None:
        shown = {k: v for k, v in stimulus.items() if k != "projection_view"}
        if stimulus.get("projection_view") is not None:
            shown["projection"] = stimulus["projection_view"]
        params["stimulus"] = shown
    try:
        output = await ctx.port.call_capacity(f"{ref['context']}/{ref['capacity']}", params, timeout_s=pilot_refs.timeout_s(ref))
    except NotFound as exc:       # the Capacity is missing: this is not the continuity vanishing
        # An admitted caller gets one answer for "no such capacity", "not authorized" and "a Matter the call names does not exist":
        # the engine does not reveal which (SECURITY.md, invariant 7), so the message says all that the answer can mean.
        raise ConsistencyError("the Capacity pilot referenced by pilot_ref, or an element its call names, does not exist or may not be used: "
                               + exc.message, details={"pilot_ref": ref}) from exc
    if isinstance(output, dict):
        output = decode_provider_output("pilot_output", output)       # a strict step schema carries free values as JSON text: same decoding as a pilot_definition's
    try:
        used = await _used_intention_ids(ctx)
        normalized = await _normalize_decision(ctx, {}, output, used)           # a plan's output is written by code and normalized the same way
        output = await _validate_decision(ctx, normalized["output"], used, [])
    except InvalidRequest as exc:
        await append_trace(ctx.port, ctx.cid, "error", {"event": "pilot_output_invalid", "errors": exc.details.get("errors", [exc.message])})
        raise
    if group is not None:
        await _complete_group(ctx, group["id"], consume=group.get("received", []))
    return await _apply(ctx, continuity, output)


async def _project(ctx: Ctx, projection: Dict[str, Any], mode: str, budget) -> Dict[str, Any]:
    if ctx.capacity_ref is None:        # a pilot_definition sends decisions, which already say their effects: those lines are neither sent nor counted
        projection = dict(projection, exclude_kinds=sorted(set(projection.get("exclude_kinds") or []) | set(EFFECT_KINDS)))
    params: Dict[str, Any] = {"continuity_id": ctx.cid, "projection": projection, "mode": mode}
    if budget is not None:
        params["budget"] = budget
    if ctx.pilot.get("default_projection"):                  # read once with the pilot_definition, passed as a value
        params["default_projection"] = ctx.pilot["default_projection"]
    return await ctx.port.call_capacity(f"{CONTEXT}/continuity/continuity.project", params)


async def _prepare_model(ctx: Ctx, journal) -> None:
    if ctx.pilot.get("model") is not None:
        return
    # Keep one route for the journal whose assistant blocks may belong to that provider.
    for line in reversed(journal.thread()):
        if line.get("kind") != "completion":
            continue
        content = line.get("content") or {}
        origin = line.get("from", "")
        if content.get("step") in ("decision", mcp.TOOL_TURN) and origin.startswith("model:"):
            provider, _, model = origin[len("model:"):].partition("/")
            if provider and model:
                ctx.pilot = {**ctx.pilot, "model": {"provider": provider, "model": model, "effort": content.get("inference_effort"),
                                                   "protocol": content.get("inference_protocol")}}
                return
    route = await ctx.port.call_capacity("/root/llm/infer.resolve", {})
    ctx.pilot = {**ctx.pilot, "model": route}



def _window_of(ctx: Ctx) -> Optional[int]:
    """The context window the pilot is given (limits.context_tokens of its pilot_ref), when there is one."""
    for source in (ctx.pilot_ref, ctx.capacity_ref, ctx.pilot):
        value = ((source or {}).get("limits") or {}).get("context_tokens")
        if isinstance(value, int) and not isinstance(value, bool) and value > 0:
            return value
    return None


async def _infer(ctx: Ctx, request: Dict[str, Any]) -> Any:
    from inference_decide import infer
    return await infer(ctx, request)


async def _normalize_decision(ctx: Ctx, pilot, output, used_ids):
    return await ctx.port.call_capacity(f"{CONTEXT}/decision/decision.normalize", {
        "pilot": pilot, "output": output, "used_intention_ids": sorted(used_ids or ()),
    })


async def _validate_decision(ctx: Ctx, output, used_ids, instances):
    result = await ctx.port.call_capacity(f"{CONTEXT}/decision/decision.validate", {
        "output": output, "used_intention_ids": sorted(used_ids or ()), "instances": instances,
    })
    return result["output"]


def declare_families(pilot: Dict[str, Any], output: Dict[str, Any]) -> Dict[str, Any]:
    """An intention aimed at a capacity that the pilot_definition lists is routed with the family the definition declares (user by default),
    whatever the model wrote: the architect knows it, the model guesses it."""
    families = {c.get("ref"): c.get("target_type") or "user" for c in memory.known_capacities(pilot)}
    for intention in output.get("intentions") or []:
        if isinstance(intention, dict) and intention.get("target_capacity") in families:
            intention["target_type"] = families[intention["target_capacity"]]
    return output


async def _record_decision(ctx: Ctx, message_id: Optional[str], said: Any) -> None:
    """The decision of the pilot, as it wrote it, is a line of the journal before any of its effects: it is what the model reads back of itself."""
    provider, model = _model_of(ctx.pilot)
    content = {"step": "decision", "output": said}
    route = ctx.pilot.get("model")
    if isinstance(route, dict) and route.get("effort"):
        content["inference_effort"] = route["effort"]
    if isinstance(route, dict) and route.get("protocol"):
        content["inference_protocol"] = route["protocol"]
    await continuity_store.append(ctx.port, ctx.cid, [{
        "kind": "completion", "id": new_id("decision"), "content": content,
        "from": f"model:{provider}/{model}", "to": f"continuity:{ctx.cid}", "correlation": {"causation_id": message_id} if message_id else {}}])


async def _trace_repairs(ctx: Ctx, repairs: List[Dict[str, Any]]) -> None:
    """What the code had to write or correct is a fact of the journal: it measures what the model gets wrong, and says where to improve what it is given."""
    if repairs:
        await append_trace(ctx.port, ctx.cid, "event", {"event": "output_repaired", "repairs": repairs})


def _what_the_model_wrote(ctx: Ctx, output: Any) -> Dict[str, Any]:
    """The invalid output as the model wrote it (bounded) and why the provider stopped: without them an invalid answer cannot be diagnosed afterwards."""
    text = output if isinstance(output, str) else json.dumps(output, ensure_ascii=False, default=str)
    return {"output": text[:2000], **({"finish_reason": ctx.last_finish} if ctx.last_finish else {})}


async def _used_intention_ids(ctx: Ctx) -> set:
    return set((await continuity_store.get(ctx.port, ctx.cid)).intention_ids)


async def _infer_valid(ctx: Ctx, request: Dict[str, Any], used_ids: Optional[set] = None):
    from inference_decide import infer_valid
    return await infer_valid(ctx, request, used_ids)

# =============================================================================
def pilot_reference(pilot_ref: Any) -> Optional[str]:
    """A pilot_ref read as a reference the policy can judge: <context>/<capacity> for a Capacity pilot, <context>/<matter_id> for a Matter pilot."""
    if not isinstance(pilot_ref, dict) or not isinstance(pilot_ref.get("context"), str):
        return None
    name = pilot_ref.get("capacity") if pilot_refs.is_capacity(pilot_ref) else pilot_ref.get("matter_id")
    return f"{pilot_ref['context'].rstrip('/')}/{name}" if isinstance(name, str) and name else None


def _params_of(intention: Dict[str, Any]) -> Dict[str, Any]:
    """The parameters of an intention where the core looks into them: {} when they are not an object (a model may write a
    plain string; the capacity refuses it before any effect), as in Rust (review J1-01)."""
    params = intention.get("parameters")
    return params if isinstance(params, dict) else {}


def _refusal_of(intention: Dict[str, Any], allowed, forbidden, allowed_contexts, forbidden_contexts) -> Optional[str]:
    """Why the policy refuses an intention: its target, and for a launch the pilot it names too. An intention to another instance is decided by
    that instance: the policy of the pilot applies to local intentions only (remote_instances)."""
    if remote.is_remote(remote.instance_of(intention)):
        return None
    target = intention.get("target_capacity")
    if isinstance(target, str) and target.startswith(mcp.PROTECTED_PREFIX):
        return "the MCP namespace is reached through native tools only, never by an intention"
    why = refusal(allowed, forbidden, target, allowed_contexts, forbidden_contexts)
    written = {memory.MEMORIZE: "memory", requirement.EMIT: "requirement"}.get(target)
    if not why and written:                              # a memory or a Requirement is written in the Context it names: the policy applies to it too
        candidate = _params_of(intention).get("candidate")
        where = candidate.get("context") if isinstance(candidate, dict) else None
        if where is not None:                            # absent or malformed: the capacity refuses it before any effect
            reason = context_refusal(where, allowed_contexts, forbidden_contexts)
            return f"the {written} would be written in {where}: {reason}" if reason else None
    if why or not (isinstance(target, str) and target.endswith("/pilot.launch")):
        return why
    ref = pilot_reference(_params_of(intention).get("pilot_ref"))
    if ref is None:
        return None                      # malformed: pilot.launch refuses it before any effect
    reason = refusal(allowed, forbidden, ref, allowed_contexts, forbidden_contexts)
    return f"the pilot to launch {ref}: {reason}" if reason else None


async def _apply(ctx: Ctx, continuity: Dict[str, Any], output: Dict[str, Any]) -> Dict[str, Any]:
    # Native call within the owning wrapper. The run's delegation and background tasks
    # retain exactly the same scope as the cognitive loop.
    from decision_apply import apply
    return await apply(ctx, continuity, output)


async def _complete_group(ctx: Ctx, group_id: str, *, consume: Optional[List[Dict[str, Any]]] = None) -> None:
    for item in consume or []:       # the captured results were consumed by the resumed inference
        try:
            await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.ack", {"continuity_id": ctx.cid, "message_id": item["message_id"], "run_id": ctx.run_id})
        except (NotFound, Refused):
            pass                     # already acknowledged
    def compute(f):
        remaining = [g for g in f["active_wait_groups"] if g["id"] != group_id]
        if len(remaining) == len(f["active_wait_groups"]):
            return None, None
        f["active_wait_groups"] = remaining
        return f, None
    await update_matter(ctx.port, ctx.ids.runtime, compute, continuity_id=ctx.cid, schema="runtime")
    await append_trace(ctx.port, ctx.cid, "event", {"event": "wait_group_completed", "wait_group_id": group_id})



def build_response_message(cid: str, intention: Dict[str, Any], response: Dict[str, Any]) -> Dict[str, Any]:
    """The canonical Message of a Response: never send the raw Response to mailbox.send."""
    instance = remote.instance_of(intention)
    content: Dict[str, Any] = {"response": response}
    if remote.is_remote(instance):
        content["instance"] = instance                   # the answer of another instance says so
    return {
        "id": f"response_{cid}_{intention['id']}",        # deterministic: a repeated delivery is an idempotent retry
        "from": remote.dispatch_ref(intention["target_capacity"], instance),
        "to": cid,
        "kind": "capacity_response",
        "content": content,
        "correlation": {"intention_id": intention["id"]},
    }



async def _mcp_tools(ctx: Ctx) -> Optional[List[Dict[str, Any]]]:
    """The native tools offered to this inference: the gateway's projection for the pilot's servers, asked once per run and kept for it (the
    same tools in the same order keep the provider's cache prefix). None for a pilot without an mcp section. An optional MCP that cannot be
    prepared leaves the pilot without tools; a mandatory one fails the treatment."""
    section = mcp.section(ctx.pilot)
    if section is None or ctx.capacity_ref is not None:
        return None
    now = asyncio.get_running_loop().time()
    if ctx.mcp_projection is not None and now - ctx.mcp_projection["at"] < mcp.PROJECTION_REFRESH_S:
        return ctx.mcp_projection["tools"] or None
    if ctx.mcp_projection is not None and mcp.tool_turn_open((await ctx.port.matter_read(ctx.ids.runtime)).content["active_wait_groups"]):
        return ctx.mcp_projection["tools"] or None          # never a new projection while a tool turn waits for its results
    try:
        mcp.require_key()                                      # no key: no tool is offered, rather than tools that can never be called
        payload = await ctx.port.call_capacity(mcp.TOOLS_CAPACITY, {"servers": list(section.get("servers") or []),
                                                                    "mandatory": list(section.get("mandatory") or [])})
    except (mcp.McpUnavailable, AgenticError, asyncio.TimeoutError) as exc:
        await append_trace(ctx.port, ctx.cid, "error", {"event": "mcp_unavailable", "error": str(exc)})
        if section.get("mandatory"):
            raise AgenticError(f"a mandatory MCP server cannot be prepared: {exc}") from exc
        ctx.mcp_projection = {"projection_id": None, "tools": [], "at": now,
                              "unavailable": [{"server": alias, "reason": "gateway_unavailable"} for alias in section.get("servers") or []]}
        return None
    tools = [{"name": t["model_name"], "description": t.get("description") or "", "input_schema": t["input_schema"]} for t in payload.get("tools") or []]
    ctx.mcp_projection = {"projection_id": payload.get("projection_id"), "tools": tools, "at": now, "unavailable": payload.get("unavailable") or []}
    await append_trace(ctx.port, ctx.cid, "event", {"event": "mcp_projection", "projection_id": payload.get("projection_id"),
                                                     "registry_version": payload.get("registry_version"), "tools": [t["name"] for t in tools],
                                                     "unavailable": payload.get("unavailable") or []})
    return tools or None


async def _record_tool_turn(ctx: Ctx, message_id: Optional[str], output: Dict[str, Any]) -> Dict[str, Any]:
    """The tool turn of the model is its decision line, written before any call: the exact assistant turn (sent back unchanged at the next
    inference) and, for each call, the call_id it is executed under."""
    calls = [{"id": c.get("id"), "call_id": mcp.call_id(ctx.cid, str(c.get("id"))), "name": c.get("name"), "arguments": c.get("arguments")}
             for c in output.get("tool_calls") or []]
    projection_id = (ctx.mcp_projection or {}).get("projection_id")
    provider, model = _model_of(ctx.pilot)
    content = {"step": mcp.TOOL_TURN, "assistant_content": output.get("assistant_content") or [], "projection_id": projection_id,
               "calls": [{k: c[k] for k in ("id", "call_id", "name")} for c in calls]}
    route = ctx.pilot.get("model")
    if isinstance(route, dict) and route.get("effort"):
        content["inference_effort"] = route["effort"]
    if isinstance(route, dict) and route.get("protocol"):
        content["inference_protocol"] = route["protocol"]
    await continuity_store.append(ctx.port, ctx.cid, [{
        "kind": "completion", "id": new_id("decision"),
        "content": content,
        "from": f"model:{provider}/{model}", "to": f"continuity:{ctx.cid}", "correlation": {"causation_id": message_id} if message_id else {}}])
    return {"calls": calls, "projection_id": projection_id}


async def _apply_mcp(ctx: Ctx, turn: Dict[str, Any]) -> Dict[str, Any]:
    """The calls of a tool turn: the whole batch is checked first; then one wait group over all of them, created before the first is sent,
    and one awaited intention to the gateway per call. A call that is not sent gets an explicit answer, so the turn always has one result
    per call and the run resumes when all are there."""
    calls = turn["calls"]
    offered = {t["name"] for t in (ctx.mcp_projection or {}).get("tools") or []}
    why = mcp.check_batch(calls, offered, mcp.max_calls(ctx.pilot))
    envelopes: Dict[str, str] = {}
    if why is None:
        pilot = pilot_reference(ctx.pilot_ref) or ""
        try:
            for c in calls:
                envelopes[c["call_id"]] = mcp.envelope(ctx.cid, c["call_id"], turn["projection_id"], c["name"], mcp.arguments_text(c["arguments"]), pilot)
        except mcp.McpUnavailable as exc:
            why = str(exc)
    group = {"id": new_id("wg_mcp"), "condition": "all", "received": [], "status": "waiting",
             "expected": [{"type": "intention", "ref": c["call_id"], "correlation": {"intention_id": c["call_id"]}} for c in calls]}
    from decision_apply import _create_wait_group, _emit
    await _create_wait_group(ctx, group)
    if why is not None:
        await append_trace(ctx.port, ctx.cid, "error", {"event": "mcp_calls_not_sent", "reason": why, "call_ids": [c["call_id"] for c in calls]})
        for c in calls:
            await _deliver(ctx, c["call_id"], mcp.not_executed(c["call_id"], "not_sent: " + why))
        return {"state": "waiting", "stimulus": None}
    for index, c in enumerate(calls):
        args_text = mcp.arguments_text(c["arguments"])
        intention = {"id": c["call_id"], "target_capacity": mcp.CALL_CAPACITY, "target_type": "user", "await_response": True,
                     "parameters": {"call_id": c["call_id"], "origin": "agentic", "envelope": envelopes[c["call_id"]],
                                    "projection_id": turn["projection_id"], "tool": c["name"], "arguments_json": args_text},
                     # the journal keeps what was called, never the envelope; the arguments are in the decision line already
                     "journal_parameters": {"call_id": c["call_id"], "tool": c["name"], "projection_id": turn["projection_id"]}}
        try:
            await _emit(ctx, intention)
        except Exception as exc:       # nothing of this call and of those after it was sent: each is answered as such
            for rest in calls[index:]:
                await _deliver(ctx, rest["call_id"], mcp.not_executed(rest["call_id"], f"not_sent: {exc}"))
            break
    return {"state": "waiting", "stimulus": None}


async def _deliver(ctx: Ctx, call: str, response: Dict[str, Any]) -> None:
    try:
        await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.send", {"continuity_id": ctx.cid, "message": build_response_message(
            ctx.cid, {"id": call, "target_capacity": mcp.CALL_CAPACITY}, response)})
    except IdentityConflict as exc:
        await _note_abandoned(ctx, call, exc)
    except (Refused, ConsistencyError):
        pass                 # already delivered under the same id


async def _note_abandoned(ctx: Ctx, intention_id: str, exc: Exception) -> None:
    """A real answer that cannot be delivered because another message already holds its id is never dropped without a trace
    (review X3-13): the abandonment is written in the journal of the continuity."""
    try:
        await append_trace(ctx.port, ctx.cid, "error", {"event": "response_delivery_abandoned", "intention_id": intention_id,
                                                        "reason": getattr(exc, "reason", ""), "error": str(exc)})
    except Exception:
        pass


async def _mcp_status_answer(ctx: Ctx, call: str) -> Optional[Dict[str, Any]]:
    """The gateway's terminal state of a call, as the answer of its intention; None when the gateway cannot give one (unknown, still in progress,
    or not reachable): the call then stays unresolved, never presented as unsent."""
    try:
        status = await ctx.port.call_capacity(mcp.STATUS_CAPACITY, {"call_id": call})
    except Exception:
        return None
    if status.get("known") and status.get("state") in ("completed", "remote_error", "outcome_unknown", "failed_before_transmission"):
        return {"status": "ok", "payload": status}
    return None
