from __future__ import annotations

from typing import Any, Dict

from substrate import memory, requirement
from substrate.errors import ConsistencyError, EngineError, NotFound
from substrate.port import BriquePort, resolve_params

CAP = "requirement.resolve"
INDEX_WAIT_S, INDEX_FIRST_S, INDEX_EVERY_S = 5.0, 0.02, 0.2   # the bound of requirement.emit


# <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

# <brique:capacity name="requirement.resolve">
# <brique:section id="#root">
async def requirement_resolve(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="requirement"), await resolve_params(params))
# </brique:capacity>


async def _current(port, ctx_id: str, name: str) -> Dict[str, Any]:
    """The requirement branch of the descriptor as it is now, or the error that says why there is none to resolve."""
    out = await requirement.reflexive(port, ctx_id, "read.meaning",
                                      {"input": [{"element_kind": "document", "element_name": name, "sections": ["objective"]}]})
    entry = next((i for i in out.get("result") or [] if i.get("element_name") == name), None)
    if not entry or not entry.get("ok"):
        raise NotFound("no such Requirement Document in this Context", details={"context": ctx_id, "id": name})
    branch = requirement.branch_of((entry.get("descriptor") or {}).get("objective"))
    if branch is None:
        raise EngineError("invalid", "not_a_requirement", "this Document is not a Requirement", {"context": ctx_id, "id": name})
    if branch.get("state") != requirement.READY:
        raise EngineError("refused", "not_ready", "this Requirement is not ready", {"context": ctx_id, "id": name})
    return branch


def _settled(branch: Dict[str, Any], status: str, resolution: Dict[str, Any], ctx_id: str, name: str) -> bool:
    """A terminal Requirement: the same resolution is confirmed (True); another one is a conflict. An open one: False."""
    if branch.get("status") not in requirement.TERMINAL:
        return False
    if branch.get("status") == status and branch.get("resolution") == resolution:
        return True
    raise ConsistencyError("this Requirement is already resolved otherwise", details={
        "context": ctx_id, "id": name, "status": branch.get("status"), "resolution": branch.get("resolution")})


def _operations(status: str, resolution: Dict[str, Any]):
    """One item, applied at once by the engine: tested open and ready, then closed with its resolution (a compare-and-set on the descriptor)."""
    base = ["objective", "requirement"]
    return [{"op": "test", "path": base + ["state"], "value": requirement.READY},
            {"op": "test", "path": base + ["status"], "value": requirement.OPEN},
            {"op": "set", "path": base + ["status"], "value": status},
            {"op": "set", "path": base + ["resolution"], "value": resolution}]


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """Close an open, ready Requirement: its terminal status and its resolution together, only if it is still open."""
    # --- #validate -------------------------------------------------------------------------------------------------
    # <brique:section id="#validate">
    ref = memory.check_ref(params.get("requirement"), ("document",), "requirement")
    status = params.get("status")
    resolution = requirement.check_resolution(status, params.get("resolution"))
    ctx_id, name = ref["ctx_id"], ref["name"]

    # --- #current: a terminal Requirement is answered without any write ---------------------------------------------
    # <brique:section id="#current">
    resolved = not _settled(await _current(port, ctx_id, name), status, resolution, ctx_id, name)

    # --- #patch: status and resolution in one conditional item ----------------------------------------------------------
    # <brique:section id="#patch">
    if resolved:
        patched = requirement.item(await requirement.reflexive(port, ctx_id, "edit.patch_meaning", {"items": [{
            "type": "document", "name": name, "semantic_patch": {"operations": _operations(status, resolution)}}]}))
        if not patched.get("ok"):
            # another resolution may have closed it since #current: the descriptor says which outcome this one has, never a second write
            if not _settled(await _current(port, ctx_id, name), status, resolution, ctx_id, name):
                error = patched.get("error") or {}
                raise EngineError(error.get("code") or "internal", "resolve_failed", error.get("message") or "the Requirement could not be resolved",
                                  {"context": ctx_id, "id": name})
            resolved = False

    # --- #publish ----------------------------------------------------------------------------------------------------
    # <brique:section id="#publish">
    is_indexed = await requirement.discoverable(port, ctx_id, name, "objective.requirement.status", status, INDEX_WAIT_S, INDEX_FIRST_S, INDEX_EVERY_S)

    # --- #confirm ----------------------------------------------------------------------------------------------------
    # <brique:section id="#confirm">
    return {"requirement": ref, "status": status, "resolved": resolved, "indexed": is_indexed}
