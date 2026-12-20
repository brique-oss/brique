from __future__ import annotations

import copy
import hashlib
import json
from typing import Any, Dict, Optional

from substrate import continuity_store, inference_window, mcp
from substrate.mailbox import _accepted, _matching_group, _consume
from substrate import pilot_ref as pilot_refs
from substrate.cas import update_matter
from substrate.controls import parse_control
from substrate.errors import ConsistencyError, IdentityConflict, InvalidRequest, NotFound, Refused
from substrate.ids import CONTEXT, check_continuity_id, matter_ids, now
from substrate.journal import append_trace
from substrate.kinds import HISTORY_ONLY_KINDS
from substrate.port import BriquePort, resolve_params
from substrate.schemas import load_schema
from substrate.states import find_entry

CAP = "mailbox.send"
KINDS = load_schema("message")["functional"]["kind"]
CORRELATION_KEYS = [k for k in load_schema("correlation")["functional"] if not k.startswith("_")]


# <brique:import name="/root/agentic/continuity/schema/correlation" signature="schema" resolution="wrapper_internal">
# <brique:import name="/root/agentic/continuity/schema/message" signature="schema" resolution="wrapper_internal">
# <brique:import name="/root/agentic/mailbox/mailbox.route" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/runtime/schema/runtime_data" signature="schema" resolution="wrapper_internal">

# <brique:capacity name="mailbox.send">
# <brique:section id="#root">
async def mailbox_send(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="mailbox"), await resolve_params(params))      # a large parameter arrives as a transit reference
# </brique:capacity>


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    cid = check_continuity_id(params.get("continuity_id"))
    # <brique:section id="#resolve_state">
    ids = matter_ids(cid)
    # <brique:section id="#prepare">
    # <brique:section id="#validate">
    message = _normalize(params.get("message"), cid)

    # --- #resolve_state: the four Matters must exist (the journal is read through the in-memory continuity) ---------
    cont, mbx, rt, journal = await _resolve_state(port, cid, ids)
    in_journal = _accepted(journal, message["id"])
    entry = find_entry(mbx.content["entries"], message["id"])

    # --- #redirect: a continuity that has a successor no longer receives anything ------------------
    successor_id = cont.content.get("successor_id")
    if successor_id:
        return await _forward(port, message, successor_id, consumed_here=in_journal is not None and entry is None)

    # --- #identity: the same id is the same message only when its content is the same -----------------
    # <brique:section id="#idempotency">
    fingerprint = fingerprint_of(message)
    known = fingerprint_of(in_journal) if in_journal is not None else (entry or {}).get("message_fingerprint")
    if known is not None and known != fingerprint:
        raise IdentityConflict("this message id was already used for a message with another content", details={"message_id": message["id"]})

    # --- #idempotency ---------------------------------------------------------------
    if in_journal is not None and entry is None:
        raise Refused("message id was accepted and consumed; reinsertion is forbidden",
                      details={"message_id": message["id"]})

    if in_journal is not None:
        # accepted message still active: the post-commit routing is completed (idempotently)
        return await port.call_capacity("/root/agentic/mailbox/mailbox.route", {"continuity_id": cid, "message_id": message["id"]})

    # --- #classify + reservation (pre-commit) ---------------------------------------
    # <brique:section id="#persist">
    # <brique:section id="#classify">
    priority = entry["priority"] if entry is not None else _classify(message, rt.content)
    # <brique:section id="#enqueue">
    await _reserve(port, cid, ids, message["id"], priority, fingerprint)

    # --- #append: the semantic commit point -----------------------------------------
    # waits for the inference window when an inference holds it; a user request for a working pilot_definition run opens it
    # <brique:section id="#append">
    opens = priority == "normal" and message["kind"] == "user" and _opens_window(cont.content, rt.content)
    stored = await (_append_opening(port, cid, message) if opens else _append(port, cid, message))
    # a succession may have switched the routing between the checks above and the commit: forward, never strand
    successor_id = (await port.matter_read(ids.continuity)).content.get("successor_id")
    if successor_id:
        result = await _forward(port, stored, successor_id, consumed_here=False)
        await _consume(port, cid, ids, message["id"])
        return result

    # --- #route (post-commit, idempotent) -------------------------------------------
    return await port.call_capacity("/root/agentic/mailbox/mailbox.route", {"continuity_id": cid, "message_id": stored["id"]})


# ---------------------------------------------------------------------------------
async def _forward(port, message: Dict[str, Any], successor_id: str, *, consumed_here: bool) -> Dict[str, Any]:
    """Hand the message to the successor, following the chain to the active continuity of the lineage."""
    if consumed_here:
        successor = await continuity_store.get(port, successor_id)
        if not successor.has(message["id"]):
            raise Refused("message id was accepted and consumed; reinsertion is forbidden", details={"message_id": message["id"]})
    forwarded = {k: v for k, v in message.items() if k not in ("seq", "to")}
    result = await port.call_capacity(f"{CONTEXT}/mailbox/mailbox.send", {"continuity_id": successor_id, "message": forwarded})
    result["redirected_to"] = result.get("redirected_to") or result.get("continuity_id", successor_id)   # deepest hop wins
    return result


async def _resolve_state(port, cid, ids):
    try:
        cont, mbx, rt = await port.matter_read_many([ids.continuity, ids.mailbox, ids.runtime])     # one request for the three state Matters
        return cont, mbx, rt, await continuity_store.get(port, cid)
    except NotFound as exc:
        raise ConsistencyError("continuity, journal, mailbox or runtime is missing", details=exc.details) from exc


def _normalize(raw: Any, cid: str) -> Dict[str, Any]:
    if not isinstance(raw, dict):
        raise InvalidRequest("message must be an object")
    mid = raw.get("id")
    if not isinstance(mid, str) or not mid.strip():
        raise InvalidRequest("message.id is required")
    if raw.get("kind") not in KINDS:
        raise InvalidRequest(f"message.kind must be one of {KINDS}")
    if raw["kind"] in HISTORY_ONLY_KINDS:
        raise InvalidRequest(f"message.kind {raw['kind']!r} is history only: it is recorded by agentic_core, never sent",
                             details={"history_only": list(HISTORY_ONLY_KINDS)})
    if raw.get("content") is None:
        raise InvalidRequest("message.content is required")
    if not raw.get("from"):
        raise InvalidRequest("message.from must be explicit before persistence")
    to = raw.get("to") or cid
    if to != cid:
        raise InvalidRequest("message.to must designate the target continuity", details={"to": to, "continuity_id": cid})
    correlation = raw.get("correlation") or {}
    if not isinstance(correlation, dict) or any(k not in CORRELATION_KEYS for k in correlation):
        raise InvalidRequest("message.correlation has unknown keys", details={"allowed": CORRELATION_KEYS})
    if raw.get("kind") == "control":
        parse_control(raw.get("content"))
    # a caller-provided seq is never authoritative; the content is written as is, whatever its size
    return {"id": mid.strip(), "from": raw["from"], "to": cid, "kind": raw["kind"], "content": copy.deepcopy(raw["content"]),
            "created_at": raw.get("created_at") or now(), "correlation": copy.deepcopy(correlation)}


def _classify(message: Dict[str, Any], runtime_state: Dict[str, Any]) -> str:
    if message["kind"] == "control":
        return "control"
    return "expected" if _matching_group(runtime_state, message) is not None else "normal"


def fingerprint_of(message: Dict[str, Any]) -> str:
    """What a message is, apart from what the system gives it: from, kind, content and correlation, as canonical JSON. Not seq, not to (always
    the continuity), not created_at (given by the caller or by the system)."""
    canonical = json.dumps({"from": message.get("from"), "kind": message.get("kind"), "content": message.get("content"),
                            "correlation": message.get("correlation") or {}}, ensure_ascii=False, sort_keys=True, separators=(",", ":"))
    return "sha256:" + hashlib.sha256(canonical.encode("utf-8")).hexdigest()


async def _reserve(port, cid, ids, message_id: str, priority: str, fingerprint: str) -> None:
    def compute(f):
        if find_entry(f["entries"], message_id) is not None:
            return None, None
        f["entries"].append({"message_id": message_id, "priority": priority, "status": "pending", "message_fingerprint": fingerprint})
        return f, None
    await update_matter(port, ids.mailbox, compute, continuity_id=cid, schema="mailbox")


def _opens_window(header: Dict[str, Any], runtime_state: Dict[str, Any]) -> bool:
    """A user request opens the window when the run can absorb it. A native tool turn must receive its results first."""
    return (not pilot_refs.is_capacity(header["pilot_ref"])
            and runtime_state.get("status") in ("running", "waiting")
            and not mcp.tool_turn_open(runtime_state.get("active_wait_groups") or []))


async def _append(port, cid, message: Dict[str, Any]) -> Dict[str, Any]:
    """The semantic commit point: one line appended to the journal (seq is its line number), then the in-memory continuity updated.

    While an inference holds the window the append waits its turn, with a `running` acknowledgement so that the caller (the delivery of
    the answer of a tool, for one) does not expire."""
    if inference_window.closed_for(cid):
        async with port.keepalive():
            return (await continuity_store.append(port, cid, [message]))[0]
    return (await continuity_store.append(port, cid, [message]))[0]


async def _append_opening(port, cid, message: Dict[str, Any]) -> Dict[str, Any]:
    """The append of a user request for a working run: written inside the window it opens, then reserved for the run that absorbs it."""
    async def write() -> Dict[str, Any]:
        async with inference_window.hold(cid, yielding=port.yielding) as window:
            stored = (await continuity_store.append(port, cid, [message]))[0]
            window.reserve([message["id"]])
            return stored
    if inference_window.closed_for(cid):
        async with port.keepalive():
            return await write()
    return await write()


# ---------------------------------------------------------------------------------
