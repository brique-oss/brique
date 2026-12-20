from __future__ import annotations

from typing import Any, Dict, List

from substrate import memory, requirement
from substrate.errors import AgenticError, InvalidRequest
from substrate.port import BriquePort, resolve_params

CAP = "requirement.read"


# <brique:capacity name="requirement.read">
# <brique:section id="#root">
async def requirement_read(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="requirement"), await resolve_params(params))
# </brique:capacity>


def _error(ref: Dict[str, str], code: str, reason: str, message: str) -> Dict[str, Any]:
    return {"requirement": ref, "ok": False, "error": {"code": code, "message": message, "reason": reason}}


def _full(substance: Dict[str, Any], branch: Dict[str, Any]) -> Dict[str, Any]:
    """The whole Requirement: the need as expressed, and from the descriptor its meanings, associations and, when closed, its resolution."""
    content = dict(substance, semantic=branch.get("meaning") if isinstance(branch.get("meaning"), dict) else {},
                   associated_element_id=list(branch.get("associated_element_id") or []))
    if isinstance(branch.get("resolution"), dict):
        content["resolution"] = branch["resolution"]
    return content


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """Return, for each Requirement reference, the content stored at the requested depth and its status."""
    # --- #validate: references and depth, grouped by Context -----------------------------------------------------
    # <brique:section id="#validate">
    refs = params.get("requirements")
    depth = params.get("depth")
    if not isinstance(refs, list) or not refs:
        raise InvalidRequest("requirements is required: a non-empty list of element_ref of kind document")
    refs = [memory.check_ref(r, ("document",), "a requirement reference") for r in refs]
    if depth not in requirement.READ_DEPTHS:
        raise InvalidRequest("depth must be evocation, description or full", details={"depth": depth})
    groups: Dict[str, List[str]] = {}
    for ref in refs:
        names = groups.setdefault(ref["ctx_id"], [])
        if ref["name"] not in names:
            names.append(ref["name"])

    # --- #resolve: at most two reflexive calls per Context, whatever the number of Requirements in it ----------------
    # <brique:section id="#resolve">
    resolved: Dict[tuple, Any] = {}
    for ctx_id, names in groups.items():
        try:
            # <brique:section id="#descriptors">
            objectives = await memory.read_objectives(port, ctx_id, names)       # #descriptors
            # <brique:section id="#paths">
            targets = await memory.read_targets(port, ctx_id, names)             # #paths
        except AgenticError as exc:                                              # a Context unreachable or not readable: each of its Requirements says so
            for name in names:
                resolved[(ctx_id, name)] = (exc.code, exc.reason, exc.message)
            continue
        for name in names:
            found, objective = objectives.get(name, (False, None))
            branch = requirement.branch_of(objective) if found else None
            if not found:
                resolved[(ctx_id, name)] = ("not_found", "not_found", "no such Document in this Context")
            elif branch is None:
                resolved[(ctx_id, name)] = ("invalid", "not_a_requirement", "this Document is not a Requirement")
            elif branch.get("state") != requirement.READY:
                resolved[(ctx_id, name)] = ("refused", "not_ready", "this Requirement is not ready")
            else:
                has_path, path = targets.get(name, (False, None))
                resolved[(ctx_id, name)] = (path, branch) if has_path else ("not_found", "not_found", "the substance of this Requirement cannot be resolved")

    # --- #load + #extract: each substance decoded once, the requested depth taken in the order of the request ---------
    loaded: Dict[tuple, Any] = {}
    results = []
    for ref in refs:
        key = (ref["ctx_id"], ref["name"])
        target = resolved[key]
        if len(target) == 3:
            results.append(_error(ref, *target))
            continue
        path, branch = target
        if key not in loaded:
            try:
                # <brique:section id="#load">
                loaded[key] = requirement.check_substance(memory.read_file(path))
            except FileNotFoundError:
                loaded[key] = ("not_found", "not_found", "the substance file is missing")
            except (ValueError, OSError) as exc:
                loaded[key] = ("invalid", "invalid_substance", f"the substance cannot be read as a Requirement: {exc}")
        value = loaded[key]
        if isinstance(value, tuple):
            results.append(_error(ref, *value))
            continue
        # <brique:section id="#extract">
        content = _full(value, branch) if depth == "full" else value[depth]
        results.append({"requirement": ref, "depth": depth, "content": content, "status": branch.get("status"), "ok": True})
    return {"results": results, "total": len(results)}
