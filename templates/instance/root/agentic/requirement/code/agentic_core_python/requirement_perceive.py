from __future__ import annotations

import asyncio
import json
from typing import Any, Dict, List

from substrate import memory, requirement
from substrate.errors import AgenticError, InvalidRequest
from substrate.port import BriquePort, resolve_params

CAP = "requirement.perceive"
DEFAULT_LIMIT, MAX_LIMIT = 10, 100
DEFAULT_REPORT_BYTES = 8192
SCAN = 400                                     # the most candidates one search examines to fill a report: never the whole world
READY = {"path": "objective.requirement.state", "op": "EQ", "value": requirement.READY}
STATUS = "objective.requirement.status"
ASSOCIATED = "objective.requirement.associated_element_id"
SEMANTIC_ROOT = "objective.requirement.meaning."
OPS = ("EQ", "LIKE", "EXISTS")
MODES = ("strict", "subtree")
WORLD = "world"


# <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

# <brique:capacity name="requirement.perceive">
# <brique:section id="#root">
async def requirement_perceive(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="requirement"), await resolve_params(params))
# </brique:capacity>


def _bounded_int(params: Dict[str, Any], key: str, default: int, low: int, high=None) -> int:
    value = params.get(key, default)
    value = default if value is None else value
    if isinstance(value, bool) or not isinstance(value, int) or value < low or (high is not None and value > high):
        bound = f"an integer from {low} to {high}" if high is not None else "a positive integer"
        raise InvalidRequest(f"{key} is {bound}", details={key: value})
    return value


def _situation(params: Dict[str, Any]):
    contexts = params.get("contexts") or []
    elements = params.get("elements") or []
    filters = params.get("semantic_filters") or []
    excluded = params.get("exclude_requirements") or []
    statuses = params.get("status")
    statuses = [requirement.OPEN] if statuses is None else statuses
    for name, value in (("contexts", contexts), ("elements", elements), ("semantic_filters", filters), ("exclude_requirements", excluded),
                        ("status", statuses)):
        if not isinstance(value, list):
            raise InvalidRequest(f"{name} must be a list")
    if any(not memory.valid_context(c) for c in contexts):
        raise InvalidRequest("contexts are absolute canonical Context paths (/root/...)", details={"contexts": contexts})
    mode = params.get("context_mode") or "strict"
    if mode not in MODES:
        raise InvalidRequest("context_mode is strict or subtree", details={"context_mode": mode})
    scope = params.get("scope")
    if scope not in (None, WORLD):
        raise InvalidRequest("scope is world or absent", details={"scope": scope})
    if not statuses or any(s not in requirement.STATUSES for s in statuses):
        raise InvalidRequest("status is a non-empty list of open, satisfied and obsolete", details={"status": statuses})
    elements = [memory.check_ref(e, requirement.ELEMENT_KINDS, "an encountered element") for e in elements]
    excluded = [memory.check_ref(e, ("document",), "an excluded requirement") for e in excluded]
    for f in filters:
        path = str(f.get("path", "")) if isinstance(f, dict) else ""
        if not isinstance(f, dict) or not path.startswith(SEMANTIC_ROOT) or len(path) == len(SEMANTIC_ROOT) or str(f.get("op", "")).upper() not in OPS:
            raise InvalidRequest("a semantic filter is { path, op, value, match } with path under objective.requirement.meaning and op EQ, LIKE or EXISTS",
                                 details={"filter": f})
    if not contexts and not elements and not filters and scope != WORLD:
        raise InvalidRequest("an empty situation: give contexts, elements or semantic_filters, or scope world to browse every accessible Requirement")
    limit = _bounded_int(params, "limit", DEFAULT_LIMIT, 1, MAX_LIMIT)
    size = _bounded_int(params, "max_report_bytes", DEFAULT_REPORT_BYTES, 1)
    unique = lambda xs: list(dict.fromkeys(xs))                                    # noqa: E731
    return (unique(contexts), mode, elements, filters, scope == WORLD, unique(statuses), {memory.element_id(e) for e in excluded}, limit, size)


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """A situated encounter, or the explicit browsing of the world, becomes a bounded view of the accessible Requirements of the requested
    status, as evocations with the reasons they were found."""
    # --- #situation --------------------------------------------------------------------------------------------------
    # <brique:section id="#situation">
    contexts, mode, elements, filters, world, statuses, excluded, limit, size = _situation(params)
    element_ids = [memory.element_id(e) for e in elements]
    situated_search = bool(contexts or elements)
    unavailable: List[Dict[str, Any]] = []
    cut = [False]
    published = [READY, {"path": STATUS, "op": "EQ", "value": statuses, "match": "any"}]

    async def query(ctx_id: str, ctx_mode: str, extra: List[Dict[str, Any]]) -> List[Dict[str, str]]:
        out = await port.call_capacity("/root/meaning.query", {"ctx_id": ctx_id, "ctx_mode": ctx_mode, "filters": extra + published, "limit": SCAN},
                                       to_type="reflexive")
        rows = out.get("result") or []
        if len(rows) >= SCAN:                                    # the search stopped at its bound: what it did not examine may match
            cut[0] = True
        return [r for r in rows if r.get("element_type") == "document"]

    # --- #search: #situated, #associative, #semantic and #world run together -------------------------------------------
    async def guarded(kind, ref, search):
        try:
            return await search
        except AgenticError as exc:
            unavailable.append({"kind": kind, "ref": ref, "reason": exc.reason})
            return []

    # <brique:section id="#search">
    # <brique:section id="#situated">
    searches = [guarded("context", c, query(c, mode, [])) for c in contexts]
    if element_ids:
        # <brique:section id="#associative">
        searches.append(guarded("element", element_ids, query("/root", "subtree", [{"path": ASSOCIATED, "op": "EQ", "value": element_ids, "match": "any"}])))
    if filters:
        # <brique:section id="#semantic">
        searches.append(guarded("semantic", filters, query("/root", "subtree", [dict(f, op=str(f["op"]).upper()) for f in filters])))
    browse = world and not situated_search and not filters
    if browse:
        # <brique:section id="#world">
        searches.append(guarded("world", WORLD, query("/root", "subtree", [])))
    found = await asyncio.gather(*searches)
    keys = lambda rows: {(r["ctx_id"], r["name"]) for r in rows}                    # noqa: E731
    situated = set().union(*map(keys, found[:len(contexts)]))
    associated = keys(found[len(contexts)]) if element_ids else set()
    semantic = keys(found[len(contexts) + (1 if element_ids else 0)]) if filters else set()
    browsed = keys(found[-1]) if browse else set()

    # --- #aggregate: #merge, #exclude, #select ---------------------------------------------------------------------------
    # <brique:section id="#aggregate">
    # <brique:section id="#merge">
    if situated_search:
        matches = situated | associated
        if filters:
            matches &= semantic
    else:
        matches = set(semantic) if filters else browsed
    # <brique:section id="#exclude">
    matches = {m for m in matches if memory.element_id(memory.ref_of(*m)) not in excluded}
    group = lambda m: 0 if m in associated else (1 if m in situated else 2)          # noqa: E731
    # <brique:section id="#select">
    ordered = sorted(matches, key=lambda m: (group(m), m[0], m[1]))
    selected, truncated = ordered[:limit], len(ordered) > limit or cut[0]

    # #reasons: which encountered elements each selected Requirement is associated with: its own descriptor says it
    # <brique:section id="#reasons">
    holds: Dict[tuple, List[Dict[str, str]]] = {}
    for ctx_id in sorted({m[0] for m in selected if m in associated}):
        names = [m[1] for m in selected if m[0] == ctx_id and m in associated]
        try:
            objectives = await memory.read_objectives(port, ctx_id, names)
        except AgenticError:
            objectives = {}
        for name in names:
            ids = set((requirement.branch_of(objectives.get(name, (False, None))[1]) or {}).get("associated_element_id") or [])
            holds[(ctx_id, name)] = [e for e in elements if memory.element_id(e) in ids]

    # --- #evoke: the evocations and current statuses through requirement.read, within the size bound -----------------------
    # <brique:section id="#evoke">
    requirements: List[Dict[str, Any]] = []
    if selected:
        read = await port.call_capacity(requirement.READ, {"requirements": [memory.ref_of(*m) for m in selected], "depth": "evocation"})
        used = 0
        for m, result in zip(selected, read.get("results") or []):
            if not result.get("ok"):
                unavailable.append({"kind": "requirement", "ref": memory.ref_of(*m), "reason": (result.get("error") or {}).get("reason")})
                continue
            if result.get("status") not in statuses:           # resolved since it was indexed: it no longer matches
                continue
            entry = {"requirement": memory.ref_of(*m), "evocation": result["content"], "status": result["status"],
                     "matched_by": {"context": m in situated or m in browsed, "elements": holds.get(m, []), "semantic": bool(filters) and m in semantic}}
            used += len(json.dumps(entry, ensure_ascii=False).encode())
            if used > size:
                truncated = True
                break
            requirements.append(entry)
    return {"requirements": requirements, "truncated": truncated, "unavailable": unavailable}
