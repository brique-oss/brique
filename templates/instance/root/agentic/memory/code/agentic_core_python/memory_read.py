from __future__ import annotations

from typing import Any, Dict, List

from substrate import memory
from substrate.errors import AgenticError, InvalidRequest
from substrate.port import BriquePort, resolve_params

CAP = "memory.read"
SCAN = 400                                     # the most relating memories one search examines (as memory.perceive)


# <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

# <brique:capacity name="memory.read">
# <brique:section id="#root">
async def memory_read(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="memory"), await resolve_params(params))
# </brique:capacity>


def _error(ref: Dict[str, str], code: str, reason: str, message: str) -> Dict[str, Any]:
    return {"memory": ref, "ok": False, "error": {"code": code, "message": message, "reason": reason}}


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """Return, for each memory reference, the content stored at the requested depth."""
    # --- #validate: references and depth, grouped by Context -----------------------------------------------------
    # <brique:section id="#validate">
    refs = params.get("memories")
    depth = params.get("depth")
    if not isinstance(refs, list) or not refs:
        raise InvalidRequest("memories is required: a non-empty list of element_ref of kind document")
    refs = [memory.check_ref(r, ("document",), "a memory reference") for r in refs]
    if depth not in memory.READ_DEPTHS:
        raise InvalidRequest("depth must be evocation, description or full", details={"depth": depth})
    with_relations = params.get("relations", False)
    with_relations = False if with_relations is None else with_relations
    if not isinstance(with_relations, bool):
        raise InvalidRequest("relations is a boolean", details={"relations": with_relations})
    groups: Dict[str, List[str]] = {}
    for ref in refs:
        names = groups.setdefault(ref["ctx_id"], [])
        if ref["name"] not in names:
            names.append(ref["name"])

    # --- #resolve: at most two reflexive calls per Context, whatever the number of memories in it --------------------
    # <brique:section id="#resolve">
    resolved: Dict[tuple, Any] = {}
    declared: Dict[tuple, Any] = {}                                       # the relations each memory declares, from its descriptor
    for ctx_id, names in groups.items():
        try:
            # <brique:section id="#descriptors">
            objectives = await memory.read_objectives(port, ctx_id, names)       # #descriptors
            # <brique:section id="#paths">
            targets = await memory.read_targets(port, ctx_id, names)             # #paths
        except AgenticError as exc:                                              # a Context unreachable or not readable: each of its memories says so
            for name in names:
                resolved[(ctx_id, name)] = (exc.code, exc.reason, exc.message)
            continue
        for name in names:
            found, objective = objectives.get(name, (False, None))
            branch = memory.memory_branch({"objective": objective}) if found else None
            if not found:
                resolved[(ctx_id, name)] = ("not_found", "not_found", "no such Document in this Context")
            elif branch is None:
                resolved[(ctx_id, name)] = ("invalid", "not_a_memory", "this Document is not a memory")
            elif branch.get("state") != memory.READY:
                resolved[(ctx_id, name)] = ("refused", "not_ready", "this memory is not ready")
            else:
                declared[(ctx_id, name)] = memory.relations_of(branch)
                has_path, path = targets.get(name, (False, None))
                resolved[(ctx_id, name)] = path if has_path else ("not_found", "not_found", "the substance of this memory cannot be resolved")

    # --- #load + #extract: each substance decoded once, the requested depth taken in the order of the request ---------
    loaded: Dict[tuple, Any] = {}
    results = []
    for ref in refs:
        key = (ref["ctx_id"], ref["name"])
        target = resolved[key]
        if isinstance(target, tuple):
            results.append(_error(ref, *target))
            continue
        if key not in loaded:
            try:
                # <brique:section id="#load">
                loaded[key] = memory.check_substance(memory.read_file(target))
            except FileNotFoundError:
                loaded[key] = ("not_found", "not_found", "the substance file is missing")
            except (ValueError, OSError) as exc:
                loaded[key] = ("invalid", "invalid_substance", f"the substance cannot be read as a memory: {exc}")
        value = loaded[key]
        if isinstance(value, tuple):
            results.append(_error(ref, *value))
            continue
        # <brique:section id="#extract">
        content = value if depth == "full" else value[depth]
        results.append({"memory": ref, "depth": depth, "content": content, "ok": True})

    # --- #relations: only when asked, so that a reading without them is exactly as before ------------------------------------
    # <brique:section id="#relations">
    if with_relations:
        keys = list(dict.fromkeys((r["memory"]["ctx_id"], r["memory"]["name"]) for r in results if r.get("ok")))
        related, _missed = await memory.related_by(port, keys, SCAN)
        for result in results:
            if result.get("ok"):
                key = (result["memory"]["ctx_id"], result["memory"]["name"])
                result.update(relations=declared.get(key, []), **related[key])
    return {"results": results, "total": len(results)}
