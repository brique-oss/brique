from __future__ import annotations

from typing import Any, Dict

from substrate import continuity_store, liveness
from substrate.cas import update_matter
from substrate.controls import APPLIED, DELETED, apply_when_not_running, parse_control
from substrate.errors import InvalidRequest, Refused
from substrate.ids import CONTEXT, check_continuity_id, matter_ids
from substrate.mailbox import _accepted, _matching_group, _consume
from substrate.port import BriquePort, resolve_params
from substrate.states import find_entry

CAP = "mailbox.route"

# <brique:import name="/root/agentic/mailbox/mailbox.wake" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="mailbox.route">
# <brique:section id="#root">
async def mailbox_route(runtime, params):
    return await run(BriquePort(runtime, CAP, from_context="mailbox"), await resolve_params(params))
# </brique:capacity>


async def run(port, params):
    cid = check_continuity_id(params.get("continuity_id"))
    mid = params.get("message_id")
    if not isinstance(mid, str) or not mid:
        raise InvalidRequest("message_id is required")
    ids = matter_ids(cid)
    # <brique:section id="#resolve_message">
    message = _accepted(await continuity_store.get(port, cid), mid)
    entry = find_entry((await port.matter_read(ids.mailbox)).content["entries"], mid)
    if message is None or entry is None:
        raise Refused("routing requires a durable message and an active mailbox entry", details={"message_id": mid})
    priority = entry["priority"]
    if priority not in ("expected", "control", "normal") or ((priority == "control") != (message["kind"] == "control")):
        raise InvalidRequest("stored mailbox priority contradicts the message")
    return await _route(port, cid, ids, message, priority)


async def _route(port, cid, ids, message: Dict[str, Any], priority: str) -> Dict[str, Any]:
    out = {"continuity_id": cid, "message_id": message["id"], "seq": message["seq"], "priority": priority,
           "status": "pending", "claimed_by": None, "wait_group_id": None, "wake": False, "redirected_to": None}
    if priority == "expected":
        # <brique:section id="#expected">
        await _route_expected(port, cid, ids, message, out)
    elif priority == "control":
        # <brique:section id="#control">
        await _route_control(port, cid, ids, message, out)
    if out["priority"] == "normal" and message["kind"] == "capacity_response" and await _is_late_member(port, cid, message):
        await _consume(port, cid, ids, message["id"])
        out["status"] = "consumed"
        return out
    # A control that could not be applied now (a run is in progress) stays pending: if that run is dead (an orphan: the wrapper restarted) nobody
    # would ever reach its safe point, so the continuity is woken to be taken over and the control applied. A live run is only told.
    if out["priority"] == "normal" or (out["priority"] == "control" and out["status"] in ("consumed", "pending")):
        # <brique:section id="#activate_if_needed">
        out["wake"] = (await port.call_capacity("/root/agentic/mailbox/mailbox.wake", {"continuity_id": cid}))["wake"]
    return out


async def _is_late_member(port, cid, message) -> bool:
    """A Response of an intention that a wait group expected, arriving after that group is no longer active.

    It is a late result of an already resolved wait: it enters the history, never reopens the group
    and never triggers a new inference. A Response nobody expected stays a normal message.
    """
    intention_id = (message.get("correlation") or {}).get("intention_id")
    if not intention_id:
        return False
    return intention_id in (await continuity_store.get(port, cid)).expected_refs


async def _route_expected(port, cid, ids, message, out) -> None:
    """#claim_entry + #capture + #evaluate_wait. Falls back to normal when the wait group is gone."""
    # <brique:section id="#capture">
    def capture(f):
        group = _matching_group(f, message)
        for g in f["active_wait_groups"]:
            for r in g.get("received", []):
                if r.get("message_id") == message["id"]:
                    return None, {"outcome": "captured", "group_id": g["id"], "run_id": f.get("run_id"), "satisfied": g["status"] == "satisfied"}
        if group is None:
            return None, {"outcome": "nomatch"}
        item = next(i for i in group["expected"]
                    if i.get("ref") not in {r.get("expected_ref") for r in group.get("received", [])}
                    and i.get("correlation") and all((message["correlation"] or {}).get(k) == v for k, v in i["correlation"].items()))
        group.setdefault("received", []).append({"expected_ref": item["ref"], "message_id": message["id"], "outcome": _outcome(message)})
        # <brique:section id="#evaluate_wait">
        if _satisfied(group):
            group["status"] = "satisfied"
            if f["status"] == "waiting":
                f["status"] = "running"
        return f, {"outcome": "captured", "group_id": group["id"], "run_id": f.get("run_id"), "satisfied": group["status"] == "satisfied"}

    existing = find_entry((await port.matter_read(ids.mailbox)).content["entries"], message["id"])
    if existing is not None and existing["status"] == "claimed":
        # routed already (the classification is fixed at first acceptance): a retry reports it, changes nothing
        out.update(status="claimed", claimed_by=existing.get("claimed_by"))
        return

    async with _lock(port, cid):
        result = await update_matter(port, ids.runtime, capture, schema="runtime")
        mid = message["id"]
        if result["outcome"] == "nomatch":
            def to_normal(f):
                e = find_entry(f["entries"], mid)
                if e is None or e["status"] != "pending" or e["priority"] == "normal":
                    return None, None
                e["priority"] = "normal"
                return f, None
            await update_matter(port, ids.mailbox, to_normal, schema="mailbox")
            out["priority"] = "normal"
            return

        # <brique:section id="#claim_entry">
        def claim(f):
            e = find_entry(f["entries"], mid)
            if e is None or (e["status"] == "claimed" and e.get("claimed_by") == result["run_id"]):
                return None, None
            e["status"] = "claimed"
            e["claimed_by"] = result["run_id"]
            return f, None
        await update_matter(port, ids.mailbox, claim, schema="mailbox")
    out.update(status="claimed", claimed_by=result["run_id"], wait_group_id=result["group_id"])
    if result["satisfied"]:
        liveness.notify(cid)
        out["wake"] = (await port.call_capacity("/root/agentic/mailbox/mailbox.wake", {"continuity_id": cid, "expected_run_id": result["run_id"]}))["wake"]


def _lock(port, cid):
    from substrate.locks import critical
    return critical(cid, yielding=port.yielding)


def _outcome(message: Dict[str, Any]) -> str:
    content = message.get("content")
    if message["kind"] == "capacity_response" and isinstance(content, dict):
        response = content.get("response")
        if isinstance(response, dict) and response.get("status") == "error":
            return "error"
    if isinstance(content, dict) and content.get("outcome") in ("success", "error"):
        return content["outcome"]
    return "success"


def _satisfied(group: Dict[str, Any]) -> bool:
    expected, received = group.get("expected", []), group.get("received", [])
    cond = group.get("condition")
    if cond == "all":
        return len(received) >= len(expected)
    if cond == "any":
        return len(received) >= 1
    if cond == "first_success":
        return any(r.get("outcome") == "success" for r in received) or len(received) >= len(expected)
    if cond == "n_of_m":
        return len(received) >= int(group.get("n", 0))
    return False


async def _route_control(port, cid, ids, message, out) -> None:
    action, content = parse_control(message["content"])
    rt = (await port.matter_read(ids.runtime)).content
    # <brique:section id="#state_control">
    # <brique:section id="#resume">
    # <brique:section id="#delete">
    verdict = await apply_when_not_running(port, cid, ids, action, content, rt["status"])
    if verdict == DELETED:
        out.update(status="deleted")
        return
    if verdict == APPLIED:
        mid = message["id"]

        # <brique:section id="#consume_applied_control">
        def remove(f):
            e = find_entry(f["entries"], mid)
            if e is None or e["status"] != "pending":
                return None, None
            f["entries"] = [x for x in f["entries"] if x["message_id"] != mid]
            return f, None
        await update_matter(port, ids.mailbox, remove, continuity_id=cid, schema="mailbox")
        out["status"] = "consumed"
        return
    # deferred: stays pending; a live waiting run is told that a control is waiting for its safe point
    liveness.notify(cid)
