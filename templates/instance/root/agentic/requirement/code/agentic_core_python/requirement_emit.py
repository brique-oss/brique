from __future__ import annotations

import json
from typing import Any, Dict

from substrate import memory, requirement
from substrate.errors import ConsistencyError, EngineError
from substrate.port import BriquePort, resolve_params

CAP = "requirement.emit"
INDEX_WAIT_S, INDEX_FIRST_S, INDEX_EVERY_S = 5.0, 0.02, 0.2   # the instance refreshes its projection after an edit: the check waits for it, bounded


# <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

# <brique:import name="/root/agentic/requirement/requirement.candidate.validate" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/requirement/requirement.document.compose" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="requirement.emit">
# <brique:section id="#root">
async def requirement_emit(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="requirement"), await resolve_params(params))
# </brique:capacity>


def _unresolved(ctx_id: str, name: str) -> EngineError:
    return EngineError("internal", "substance_unresolved", "the substance of the Requirement Document cannot be resolved", {"context": ctx_id, "id": name})


async def _restore_substance(port, ctx_id: str, name: str, content: Dict[str, Any]) -> None:
    """A ready Requirement whose substance file is missing, empty or no longer this need is rewritten from the same candidate; a valid
    substance is left as it is: the need, once written, never changes."""
    found, path = (await memory.read_targets(port, ctx_id, [name])).get(name, (False, None))
    if not found:
        raise _unresolved(ctx_id, name)
    try:
        if requirement.check_substance(memory.read_file(path)) == content:
            return
    except (OSError, ValueError):
        pass
    memory.write_atomically(path, content)


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """Validate a requirement candidate, then create, write and publish exactly one open Requirement Document from it, and confirm its identity."""
    # --- #validate -------------------------------------------------------------------------------------------------
    candidate = (await port.call_capacity("/root/agentic/requirement/requirement.candidate.validate", {"candidate": params.get("candidate")}))["candidate"]
    ctx_id, name = candidate["context"], candidate["id"]

    composed = await port.call_capacity("/root/agentic/requirement/requirement.document.compose", {"candidate": candidate})
    fingerprint, descriptor, content = composed["candidate_hash"], composed["descriptor"], composed["substance"]

    # --- #create, or #reconcile with the Document of the same name ---------------------------------------------------
    # <brique:section id="#calls">
    # <brique:section id="#create">
    created = requirement.item(await requirement.reflexive(port, ctx_id, "edit.create",
                                   {"items": [{"type": "document", "name": name, "content_json": json.dumps(descriptor, ensure_ascii=False)}]}))
    state, status = requirement.PENDING, requirement.OPEN
    # <brique:section id="#reconcile">
    if not created.get("ok"):
        error = created.get("error") or {}
        if (error.get("details") or {}).get("reason") != "exists" and error.get("code") != "conflict":
            raise EngineError(error.get("code") or "internal", (error.get("details") or {}).get("reason") or "edit_create_failed",
                              error.get("message") or "the Requirement Document could not be created", {"context": ctx_id, "id": name})
        found, objective = (await memory.read_objectives(port, ctx_id, [name])).get(name, (False, None))
        branch = requirement.branch_of(objective) if found else None
        if branch is None:
            raise ConsistencyError("a Document of this name exists in candidate.context and is not a Requirement", details={"context": ctx_id, "id": name})
        if branch.get("candidate_hash") != fingerprint:
            raise ConsistencyError("another Requirement of this id exists in candidate.context: choose another id", details={"context": ctx_id, "id": name})
        state, status = branch.get("state"), branch.get("status")   # the same emission: pending is resumed, ready is confirmed, never reopened
    was_created = bool(created.get("ok"))
    if state == requirement.READY:                  # confirmed, unless its substance is no longer this need: the same candidate restores it
        await _restore_substance(port, ctx_id, name, content)

    # --- #write: the path is the engine's, from the architectural identity; the file is replaced at once ----------------
    # <brique:section id="#write">
    if state != requirement.READY:
        found, path = (await memory.read_targets(port, ctx_id, [name])).get(name, (False, None))
        if not found:
            raise _unresolved(ctx_id, name)
        memory.write_atomically(path, content)

        # --- #publish: ready (the state only, never the status), then indexed before ready is reported ---------------
        # <brique:section id="#publish">
        patched = requirement.item(await requirement.reflexive(port, ctx_id, "edit.patch_meaning", {"items": [{
            "type": "document", "name": name,
            "semantic_patch": {"operations": [{"op": "set", "path": ["objective", "requirement", "state"], "value": requirement.READY}]}}]}))
        if not patched.get("ok"):
            error = patched.get("error") or {}
            raise EngineError(error.get("code") or "internal", "publish_failed", error.get("message") or "the Requirement could not be marked ready",
                              {"context": ctx_id, "id": name})
        state = requirement.READY

    is_indexed = await requirement.discoverable(port, ctx_id, name, "objective.requirement.state", requirement.READY, INDEX_WAIT_S, INDEX_FIRST_S, INDEX_EVERY_S)

    # --- #confirm ----------------------------------------------------------------------------------------------------
    # <brique:section id="#confirm">
    return {"requirement": memory.ref_of(ctx_id, name), "state": requirement.READY if is_indexed else requirement.PENDING,
            "status": status, "created": was_created, "indexed": is_indexed}
