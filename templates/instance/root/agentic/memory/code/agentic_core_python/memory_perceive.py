from __future__ import annotations

import asyncio
import json
from typing import Any, Dict, List

from substrate import memory
from substrate.errors import AgenticError, InvalidRequest
from substrate.port import BriquePort, resolve_params

CAP = "memory.perceive"
DEFAULT_LIMIT, MAX_LIMIT = 10, 100
DEFAULT_REPORT_BYTES = 8192
SCAN = 400                                     # the most candidates one search examines to fill a report: never the whole memory
READY = {"path": "objective.memory.state", "op": "EQ", "value": memory.READY}
ASSOCIATED = "objective.memory.associated_element_id"
SEMANTIC_ROOT = "objective.memory.meaning."
OPS = ("EQ", "LIKE", "EXISTS")


# <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

# <brique:capacity name="memory.perceive">
# <brique:section id="#root">
async def memory_perceive(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="memory"), await resolve_params(params))
# </brique:capacity>


def _situation(params: Dict[str, Any]):
    contexts = params.get("contexts") or []
    elements = params.get("elements") or []
    filters = params.get("semantic_filters") or []
    excluded = params.get("exclude_memories") or []
    for name, value in (("contexts", contexts), ("elements", elements), ("semantic_filters", filters), ("exclude_memories", excluded)):
        if not isinstance(value, list):
            raise InvalidRequest(f"{name} must be a list")
    if any(not memory.valid_context(c) for c in contexts):
        raise InvalidRequest("contexts are absolute canonical Context paths (/root/...)", details={"contexts": contexts})
    elements = [memory.check_ref(e, memory.ASSOCIATION_KINDS, "an encountered element") for e in elements]
    excluded = [memory.check_ref(e, ("document",), "an excluded memory") for e in excluded]
    for f in filters:
        if not isinstance(f, dict) or not str(f.get("path", "")).startswith(SEMANTIC_ROOT) or str(f.get("op", "")).upper() not in OPS:
            raise InvalidRequest("a semantic filter is { path, op, value, match } with path under objective.memory.meaning and op EQ, LIKE or EXISTS",
                                 details={"filter": f})
    if not contexts and not elements and not filters:
        raise InvalidRequest("an empty situation: give contexts, elements or semantic_filters (an empty one would search the whole memory)")
    limit = params.get("limit", DEFAULT_LIMIT)
    limit = DEFAULT_LIMIT if limit is None else limit
    if isinstance(limit, bool) or not isinstance(limit, int) or not 1 <= limit <= MAX_LIMIT:
        raise InvalidRequest(f"limit is an integer from 1 to {MAX_LIMIT}", details={"limit": limit})
    size = params.get("max_report_bytes", DEFAULT_REPORT_BYTES)
    size = DEFAULT_REPORT_BYTES if size is None else size
    if isinstance(size, bool) or not isinstance(size, int) or size < 1:
        raise InvalidRequest("max_report_bytes is a positive integer", details={"max_report_bytes": size})
    unique = lambda xs: list(dict.fromkeys(xs))                                    # noqa: E731
    return unique(contexts), elements, filters, {memory.element_id(e) for e in excluded}, limit, size


async def _query(port, ctx_id: str, mode: str, filters: List[Dict[str, Any]]) -> List[Dict[str, str]]:
    out = await port.call_capacity("/root/meaning.query", {"ctx_id": ctx_id, "ctx_mode": mode, "filters": filters + [READY], "limit": SCAN},
                                   to_type="reflexive")
    return [r for r in out.get("result") or [] if r.get("element_type") == "document"]


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """A situated encounter becomes a bounded view of its accessible ready memories, as evocations with the reasons they were found."""
    # --- #situation --------------------------------------------------------------------------------------------------
    # <brique:section id="#situation">
    contexts, elements, filters, excluded, limit, size = _situation(params)
    element_ids = [memory.element_id(e) for e in elements]
    unavailable: List[Dict[str, Any]] = []

    # --- #search: #situated, #associative and #semantic run together ----------------------------------------------------
    async def guarded(kind, ref, search):
        try:
            return await search
        except AgenticError as exc:
            unavailable.append({"kind": kind, "ref": ref, "reason": exc.reason})
            return []

    # <brique:section id="#search">
    # <brique:section id="#situated">
    searches = [guarded("context", c, _query(port, c, "strict", [])) for c in contexts]
    if element_ids:
        # <brique:section id="#associative">
        searches.append(guarded("element", element_ids, _query(port, "/root", "subtree", [{"path": ASSOCIATED, "op": "EQ", "value": element_ids, "match": "any"}])))
    if filters:
        # <brique:section id="#semantic">
        searches.append(guarded("semantic", filters, _query(port, "/root", "subtree", [dict(f, op=str(f["op"]).upper()) for f in filters])))
    found = await asyncio.gather(*searches)
    situated = {(r["ctx_id"], r["name"]) for rows in found[:len(contexts)] for r in rows}
    associated = {(r["ctx_id"], r["name"]) for rows in found[len(contexts):len(contexts) + (1 if element_ids else 0)] for r in rows}
    semantic = {(r["ctx_id"], r["name"]) for r in (found[-1] if filters else [])}

    # --- #aggregate: #merge, #exclude, #select ---------------------------------------------------------------------------
    # <brique:section id="#aggregate">
    # <brique:section id="#merge">
    matches = (situated | associated) if (contexts or elements) else set(semantic)
    if filters and (contexts or elements):
        matches &= semantic
    # <brique:section id="#exclude">
    matches = {m for m in matches if memory.element_id(memory.ref_of(*m)) not in excluded}
    group = lambda m: 0 if m in associated else (1 if m in situated else 2)          # noqa: E731
    # <brique:section id="#select">
    ordered = sorted(matches, key=lambda m: (group(m), m[0], m[1]))
    selected, truncated = ordered[:limit], len(ordered) > limit

    # which encountered elements each selected memory is associated with: its own descriptor says it
    # <brique:section id="#reasons">
    holds: Dict[tuple, List[Dict[str, str]]] = {}
    for ctx_id in sorted({m[0] for m in selected if m in associated}):
        names = [m[1] for m in selected if m[0] == ctx_id and m in associated]
        try:
            objectives = await memory.read_objectives(port, ctx_id, names)
        except AgenticError:
            objectives = {}
        for name in names:
            ids = set((memory.memory_branch({"objective": objectives.get(name, (False, None))[1]}) or {}).get("associated_element_id") or [])
            holds[(ctx_id, name)] = [e for e in elements if memory.element_id(e) in ids]

    # --- #related: the ready memories that revise, contradict or complement the selected ones (agentic_memory section 93) ---
    # <brique:section id="#related">
    related, missed = await memory.related_by(port, selected, SCAN)
    unavailable.extend(missed)

    # --- #evoke: the evocations through memory.read, within the size bound ------------------------------------------------
    # <brique:section id="#evoke">
    memories: List[Dict[str, Any]] = []
    if selected:
        read = await port.call_capacity(memory.READ, {"memories": [memory.ref_of(*m) for m in selected], "depth": "evocation"})
        used = 0
        for m, result in zip(selected, read.get("results") or []):
            if not result.get("ok"):
                unavailable.append({"kind": "memory", "ref": memory.ref_of(*m), "reason": (result.get("error") or {}).get("reason")})
                continue
            entry = {"memory": memory.ref_of(*m), "evocation": result["content"],
                     "matched_by": {"context": m in situated, "elements": holds.get(m, []), "semantic": bool(filters) and m in semantic},
                     **related[m]}
            used += len(json.dumps(entry, ensure_ascii=False).encode())
            if used > size and memories:
                truncated = True
                break
            memories.append(entry)
    return {"memories": memories, "truncated": truncated, "unavailable": unavailable}
