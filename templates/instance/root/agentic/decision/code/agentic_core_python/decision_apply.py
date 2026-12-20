from __future__ import annotations

import asyncio
from typing import Any, Dict, List, Optional
from substrate import continuity_store, inference_window, remote, mcp
from substrate.cas import update_matter
from substrate.errors import AgenticError, ConsistencyError, IdentityConflict, InvalidRequest, NotFound, Refused
from substrate.ids import CONTEXT, check_continuity_id, matter_ids, new_id
from substrate.journal import append_trace
from substrate.policy import policy_of
from substrate.port import BriquePort, resolve_params
from substrate.schemas import validate_value
from pilot_activate import (Ctx, MAX_REFUSALS, AWAIT_TIMEOUT_S, DELIVERY_ATTEMPTS, DELIVERY_BACKOFF_S,
    _refusal_of, _params_of, _decide_succession, _project, _complete_group, _background, _inflight,
    build_response_message, _mcp_status_answer, _note_abandoned)

CAP = "decision.apply"

# <brique:import name="/root/agentic/mailbox/mailbox.send" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/continuity/continuity.succeed" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/continuity/continuity.project" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="decision.apply">
# <brique:section id="#root">
async def decision_apply(runtime, params):
    port = BriquePort(runtime, CAP, from_context="decision")
    params = await resolve_params(params)
    if not port.called_by(f"{CONTEXT}/runtime", "pilot.activate"):
        raise Refused("decision.apply requires the active pilot protocol")
    cid = check_continuity_id(params.get("continuity_id"))
    ids = matter_ids(cid)
    runtime_state = (await port.matter_read(ids.runtime)).content
    if not params.get("run_id") or runtime_state.get("run_id") != params["run_id"]:
        raise Refused("the run no longer owns the continuity")
    continuity = (await port.matter_read(ids.continuity)).content
    ctx = Ctx(port, cid, ids, params["pilot"])
    ctx.run_id, ctx.capacity_ref, ctx.pilot_ref = params["run_id"], params["capacity_ref"], params["pilot_ref"]
    ctx.lineage_id, ctx.refusals, ctx.absorbed = params["lineage_id"], params["refusals"], list(params["absorbed"])
    result = await apply(ctx, continuity, params["output"])
    return {**result, "refusals": ctx.refusals, "absorbed": ctx.absorbed}
# </brique:capacity>


async def apply(ctx: Ctx, continuity: Dict[str, Any], output: Dict[str, Any]) -> Dict[str, Any]:
    """Order: intention_update, projection_request, wait_group, intentions, messages."""
    port, cid, ids = ctx.port, ctx.cid, ctx.ids
    succeeded: List[str] = []

    # --- #check_policy: the whole output is refused, with no effect at all, when one intention addresses what the pilot may not ---------
    allowed, forbidden, allowed_contexts, forbidden_contexts = policy_of(ctx.pilot, ctx.capacity_ref)
    intentions_asked = [i for i in output.get("intentions") or [] if isinstance(i, dict)]
    refused = [(i, why) for i in intentions_asked for why in [_refusal_of(i, allowed, forbidden, allowed_contexts, forbidden_contexts)] if why]
    if refused:
        failed_id = refused[0][0]["id"]
        result = {"succeeded": [], "failed": f"intention:{failed_id}",
                  "error": "refused by the pilot policy before any effect: " + "; ".join(f"intention:{i['id']} {i.get('target_capacity')} ({why})" for i, why in refused),
                  "remaining": [f"intention:{i['id']}" for i in intentions_asked if i["id"] != failed_id] + [f"message:{n}" for n in range(len(output.get("messages") or []))]}
        validate_value("execution_result", result)
        await append_trace(port, cid, "error", {"event": "intentions_refused", **result})
        ctx.refusals += 1
        if ctx.refusals >= MAX_REFUSALS:
            raise AgenticError(f"the pilot asked {ctx.refusals} times in a row for what its policy refuses")
        return {"state": "again", "stimulus": dict(result, kind="execution_result")}
    ctx.refusals = 0

    # <brique:section id="#update_intention">
    if output.get("intention_update") is not None:
        from substrate.controls import set_intention
        await set_intention(port, cid, ids, output["intention_update"])
        await append_trace(port, cid, "event", {"event": "intention_update", "intention": output["intention_update"]})
        succeeded.append("intention_update")

    succession = output.get("succession")
    if succession:
        return await _decide_succession(ctx, succession)

    # <brique:section id="#projection_request">
    request = output.get("projection_request")
    if request:
        await append_trace(port, cid, "projection", {"event": "projection_request", "request": request})
        view = await _project(ctx, request["projection"], request.get("mode", "merge"), request.get("budget"))
        await append_trace(port, cid, "projection", {"event": "projection_result", "selected_message_ids": view["selected_message_ids"],
                                                       "omitted_count": view["omitted_count"]})
        return {"state": "again", "stimulus": {"kind": "projection", "projection_view": view, "selected_message_ids": view["selected_message_ids"]}}

    group = output.get("wait_group")
    if group:
        # <brique:section id="#create_wait_group">
        await _create_wait_group(ctx, group)
        succeeded.append(f"wait_group:{group['id']}")

    # <brique:section id="#execute_intentions">
    intentions = output.get("intentions") or []
    for index, intention in enumerate(intentions):
        try:
            await _emit(ctx, intention)
            succeeded.append(f"intention:{intention['id']}")
        except Exception as exc:  # an effect failed: stop, keep earlier effects, hand the real state back to cognition
            remaining = [f"intention:{i['id']}" for i in intentions[index + 1:]] + [f"message:{n}" for n in range(len(output.get("messages") or []))]
            result = {"succeeded": succeeded, "failed": f"intention:{intention['id']}", "error": str(exc), "remaining": remaining}
            validate_value("execution_result", result)
            if group:
                await _complete_group(ctx, group["id"])     # the failed decision's wait is void: cognition re-decides
            await append_trace(port, cid, "error", {"event": "execution_error", **result})
            return {"state": "again", "stimulus": dict(result, kind="execution_result")}

    messages = output.get("messages") or []
    rt_before = (await port.matter_read(ids.runtime)).content
    final_step = not intentions and not group and not any(g["status"] in ("waiting", "satisfied") for g in rt_before["active_wait_groups"])
    current_message_id = rt_before.get("current_message_id")
    # <brique:section id="#send_messages">
    for index, pilot_message in enumerate(messages):
        try:
            await _send_message(ctx, pilot_message, current_message_id, ends_chain=final_step and index == len(messages) - 1)
            succeeded.append(f"message:{index}")
        except Exception as exc:
            result = {"succeeded": succeeded, "failed": f"message:{index}", "error": str(exc),
                      "remaining": [f"message:{n}" for n in range(index + 1, len(messages))]}
            await append_trace(port, cid, "error", {"event": "execution_error", **result})
            if group:
                await _complete_group(ctx, group["id"])
            return {"state": "again", "stimulus": dict(result, kind="execution_result")}

    rt = (await port.matter_read(ids.runtime)).content
    if any(g["status"] in ("waiting", "satisfied") for g in rt["active_wait_groups"]):
        return {"state": "waiting", "stimulus": None}
    return {"state": "complete", "stimulus": None}


async def _create_wait_group(ctx: Ctx, group: Dict[str, Any]) -> None:
    """Materialized BEFORE any awaited intention is invoked, so no Response can precede its wait."""
    def compute(f):
        if f.get("run_id") != ctx.run_id:
            raise Refused("the run no longer owns the continuity")
        if any(g["id"] == group["id"] for g in f["active_wait_groups"]):
            return None, None
        f["active_wait_groups"].append(group)
        return f, None
    await update_matter(ctx.port, ctx.ids.runtime, compute, continuity_id=ctx.cid, schema="runtime")
    await append_trace(ctx.port, ctx.cid, "event", {"event": "wait_group_created", "wait_group": group})


async def _emit(ctx: Ctx, intention: Dict[str, Any]) -> None:
    to_type = intention.get("target_type") or "user"
    target = intention.get("target_capacity") or ""
    if (intention.get("await_response") and target.endswith("/pilot.activate")
            and _params_of(intention).get("continuity_id") == ctx.cid and not _params_of(intention).get("wake")):
        raise InvalidRequest("a continuity cannot wait for its own activation")      # it would wait for the run that is asking
    instance = remote.instance_of(intention)
    line = {"id": intention["id"], "target_capacity": intention["target_capacity"],
            "parameters": intention.get("journal_parameters", intention.get("parameters")), "await_response": intention["await_response"]}
    if remote.is_remote(instance):
        line["instance"] = instance                    # where it went: the journal names the instance of a remote intention
    await append_trace(ctx.port, ctx.cid, "capacity_intention", line, to=remote.dispatch_ref(intention["target_capacity"], instance),
                       correlation={"intention_id": intention["id"]}, message_id=f"intention_{ctx.cid}_{intention['id']}")
    if not intention["await_response"]:
        # <brique:section id="#invoke_fire_and_forget">
        await ctx.port.fire_and_forget(remote.dispatch_ref(intention["target_capacity"], instance), intention.get("parameters") or {}, to_type=to_type)
        return
    _inflight.add((ctx.cid, intention["id"]))
    # <brique:section id="#invoke_awaited">
    task = asyncio.ensure_future(_awaited(ctx, intention, to_type))
    _background.add(task)
    task.add_done_callback(_background.discard)


async def _awaited(ctx: Ctx, intention: Dict[str, Any], to_type: str) -> None:
    """Invoke and wait for the Response, then deliver it as a capacity_response message.

    It runs beside the cognitive loop: the pilot is not blocked by slow members of a wait group,
    and late results of an already satisfied group enter the history without reopening it.
    """
    inference_window.forget_role()       # the task inherited the identity of the loop: the answer of a tool is an outside writer
    instances = remote.discovery_instances(intention, remote.addresses(ctx.pilot) if ctx.capacity_ref is None else [])
    params = intention.get("parameters") or {}
    try:
        if instances is not None:                      # discovery over the instances: one merged Response, with who answered
            call = lambda ref, timeout: ctx.port.call_capacity_response(ref, params, to_type=to_type, timeout_s=timeout or AWAIT_TIMEOUT_S)  # noqa: E731
            answers = await remote.ask_all(call, intention["target_capacity"], instances, remote.timeout_of(ctx.pilot))
            response = remote.discovery_response(intention["target_capacity"], params, answers)
        else:
            response = await ctx.port.call_capacity_response(remote.dispatch_ref(intention["target_capacity"], remote.instance_of(intention)), params,
                                                             to_type=to_type, timeout_s=AWAIT_TIMEOUT_S)
    except Exception as exc:
        response = {"status": "error", "error": {"origin": "wrapper", "code": "internal", "message": f"no Response obtained: {exc}"}}
    finally:
        _inflight.discard((ctx.cid, intention["id"]))
    if intention["target_capacity"] == mcp.CALL_CAPACITY and response.get("status") != "ok":
        # the gateway answers every call it took with a state: an error answer (a lost connection, a timeout, a refusal of the engine) says nothing
        # of the call itself, so the gateway is asked; what it cannot show terminal stays an error answer, read as an unknown outcome
        response = await _mcp_status_answer(ctx, intention["id"]) or response
    # <brique:section id="#record_response">
    # <brique:section id="#build_response_message">
    message = build_response_message(ctx.cid, intention, response)         # written as is in the journal, whatever its size
    last: Optional[Exception] = None
    for attempt in range(DELIVERY_ATTEMPTS):
        try:
            # <brique:section id="#deliver_response">
            await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.send", {"continuity_id": ctx.cid, "message": message})
            return
        except Refused:
            return           # the same Response was already delivered (idempotent retry)
        except IdentityConflict as exc:
            await _note_abandoned(ctx, intention["id"], exc)     # another message holds this id: this real Response is not delivered
            return
        except (NotFound, ConsistencyError):
            return           # the continuity was deleted meanwhile: a late result never recreates anything
        except (AgenticError, asyncio.TimeoutError) as exc:      # transient (a conflict, a timeout) or not: delivery is idempotent, so ask again
            last = exc
            await asyncio.sleep(DELIVERY_BACKOFF_S * (2 ** attempt))
    try:                     # no one reads a background task: the loss is written where the continuity can see it
        await append_trace(ctx.port, ctx.cid, "error", {"event": "response_delivery_failed", "intention_id": intention["id"], "error": str(last)})
    except Exception:
        pass


async def _send_message(ctx: Ctx, pilot_message: Dict[str, Any], current_message_id: Optional[str] = None, ends_chain: bool = False) -> None:
    kind, to = pilot_message["kind"], pilot_message["to"]
    correlation = dict(pilot_message.get("correlation") or {})
    out_id = new_id("out")
    # The line of the journal says which message it answers, and (the last message of a step that ends the chain) that the treatment is complete: what a
    # takeover reads to know that the message must not be answered again. What goes to another continuity keeps the correlation the model gave.
    line_correlation = dict(correlation, causation_id=current_message_id) if current_message_id else correlation
    content = {"event": "message_out", "kind": kind, "content": pilot_message["content"], **({"ends_chain": True} if ends_chain else {})}
    await append_trace(ctx.port, ctx.cid, "pilot", content, to=str(to), correlation=line_correlation, message_id=out_id)
    if kind == "continuity":
        target = check_continuity_id(to)
        correlation.setdefault("continuity_id", ctx.lineage_id)      # the id the delegating parent knows, whatever the generation
        await ctx.port.call_capacity(f"{CONTEXT}/mailbox/mailbox.send", {"continuity_id": target, "message": {
            "id": out_id, "from": f"continuity:{ctx.cid}", "to": target, "kind": "continuity",
            "content": pilot_message["content"], "correlation": correlation}})


# =============================================================================
# MCP tools of a Matter pilot (substrate/mcp.py)
