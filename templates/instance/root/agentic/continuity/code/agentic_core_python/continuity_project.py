from __future__ import annotations

import asyncio
import copy
import json
from typing import Any, Dict, List

from substrate import continuity_store
from substrate.errors import InvalidRequest, NotFound
from substrate.ids import check_continuity_id, matter_ids
from substrate.kinds import PINNED_KINDS
from substrate.port import BriquePort, resolve_params
from substrate.schemas import load_schema, validate_value

CAP = "continuity.project"
DEFINITION_KEYS = [k for k in load_schema("projection_definition")["functional"] if not k.startswith("_")]
LIST_KEYS = ("include_kinds", "exclude_kinds", "message_ids", "continuity_ids")


# <brique:import name="/root/agentic/continuity/projection.select" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="continuity.project">
# <brique:section id="#root">
async def continuity_project(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="continuity"), await resolve_params(params))      # a large parameter arrives as a transit reference
# </brique:capacity>


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """Deterministic, non-cognitive view of a continuity. Reads only; never mutates anything.

    The source is the continuity (the in-memory object built from the journal): by default the whole thread of the LLM.
    The default projection of the pilot is a value supplied by the caller; this capacity never reads pilot_definition.
    """
    cid = check_continuity_id(params.get("continuity_id"))
    # <brique:section id="#resolve_definition">
    requested = params.get("projection") or {}
    # <brique:section id="#default_mode">
    mode = params.get("mode") or "merge"
    if mode not in ("merge", "replace"):
        raise InvalidRequest("mode must be merge or replace")
    validate_value("projection_definition", requested)
    default = params.get("default_projection")
    if default is not None:
        validate_value("projection_definition", default)
    budget = params.get("budget", requested.get("budget"))
    if budget is not None and (not isinstance(budget, int) or isinstance(budget, bool) or budget <= 0):
        raise InvalidRequest("budget must be a positive integer (maximum size of the selected messages, in characters)")

    # <brique:section id="#resolve_state">
    ids = matter_ids(cid)
    # <brique:section id="#merge">
    # <brique:section id="#replace">
    definition = merge_definitions(copy.deepcopy(default) if default else {}, requested) if mode == "merge" else copy.deepcopy(requested)
    try:
        header, journal = await asyncio.gather(port.matter_read(ids.continuity), continuity_store.get(port, cid))     # the contract resolves both
        continuity = header.content                                                                                 # the header: parent, children
    except NotFound as exc:
        raise NotFound("the continuity does not exist", details={"continuity_id": cid}) from exc

    # --- optional explicit inter-continuity composition -----------------------------------
    # <brique:section id="#collect_sources">
    related_ids: List[str] = []
    if definition.get("include_parent") and continuity.get("parent_id"):
        related_ids.append(continuity["parent_id"])
    if definition.get("include_children"):
        related_ids.extend(continuity.get("children", []))
    related_ids.extend(definition.get("continuity_ids", []))
    related_ids = [r for r in dict.fromkeys(related_ids) if r != cid]

    sizes: Dict[str, int] = dict(journal.sizes)
    # <brique:section id="#local">
    groups = [(cid, await _source(port, cid, journal, definition))]
    # <brique:section id="#related">
    for related_id in related_ids:
        try:
            other = await continuity_store.get(port, related_id)
            groups.append((related_id, await _source(port, related_id, other, definition)))
            sizes.update({f"{related_id}\0{k}": v for k, v in other.sizes.items()})
        except NotFound as exc:
            raise NotFound("an explicitly referenced continuity does not exist", details={"continuity_id": related_id}) from exc

    # the pinned lines (the cognitive frame) are set aside: no filter, limit or budget touches them; they come back first
    pinned = [m for m in journal.thread() if m["kind"] in PINNED_KINDS]
    effective_budget = budget if budget is not None else definition.get("budget")
    selection = await port.call_capacity("/root/agentic/continuity/projection.select", {"continuity_id": cid, "sources": [[g, msgs] for g, msgs in groups], "effective_projection": definition, "budget": effective_budget, "sizes": sizes})
    selected, omitted = selection["messages"], selection["omitted_count"]
    selected = [(g, pinned + msgs if g == cid else msgs) for g, msgs in selected]

    # <brique:section id="#materialize_view">
    selected = [(g, copy.deepcopy(msgs)) for g, msgs in selected]       # copy only what survived the limit and the budget
    own = [m for g, msgs in selected if g == cid for m in msgs]
    related = [{"continuity_id": g, "messages": msgs} for g, msgs in selected if g != cid]
    view: Dict[str, Any] = {"definition": definition, "messages": own}
    if related:
        view["related"] = related
    selected_ids = [m["id"] for _, msgs in selected for m in msgs]
    return {"continuity_id": cid, "projection": view, "selected_message_ids": selected_ids, "omitted_count": omitted, "budget": effective_budget}


async def _source(port, cid: str, journal, definition: Dict[str, Any]) -> List[Dict[str, Any]]:
    """The lines a projection chooses from. By default the continuity: the thread of the LLM. A projection that asks for the
    follow-up kinds (event, projection, error) is served from the journal itself; control and explicit message ids from the
    retained lines."""
    kinds = set(definition.get("include_kinds") or [])
    if kinds & {"event", "projection", "error"}:
        return await continuity_store.all_messages(port, cid)
    if "control" in kinds or definition.get("message_ids"):
        return journal.messages()
    return journal.thread()


def merge_definitions(default: Dict[str, Any], requested: Dict[str, Any]) -> Dict[str, Any]:
    """merge: the request completes the default projection and never silently removes its base."""
    out = copy.deepcopy(default)
    for key, value in requested.items():
        if key in LIST_KEYS:
            out[key] = list(dict.fromkeys(list(out.get(key, [])) + list(value)))
        elif key == "correlation":
            out[key] = dict(out.get(key, {}), **value)
        else:
            out[key] = copy.deepcopy(value)
    return out

