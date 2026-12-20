from __future__ import annotations

import asyncio
import json
import time
from typing import Any, Dict

from substrate import memory
from substrate.errors import AgenticError, ConsistencyError, EngineError, InvalidRequest, NotFound
from substrate.port import BriquePort, resolve_params

CAP = "memory.memorize"
UNREACHABLE = ("context_unreachable", "unknown_context", "context_not_found")
INDEX_WAIT_S, INDEX_FIRST_S, INDEX_EVERY_S = 5.0, 0.02, 0.2   # the instance refreshes its projection after an edit: the check waits for it, bounded


# <brique:import name="/root/meaning.query" signature="capacity" resolution="engine_external">

# <brique:import name="/root/agentic/memory/memory.candidate.validate" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/memory/memory.document.compose" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="memory.memorize">
# <brique:section id="#root">
async def memory_memorize(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="memory"), await resolve_params(params))
# </brique:capacity>


async def _reflexive(port, ctx_id: str, cap: str, params: Dict[str, Any]) -> Dict[str, Any]:
    """A reflexive call on the Context of the memory: a Context the engine cannot reach is not_found, any other error is the engine's."""
    try:
        return await port.call_capacity(f"{ctx_id}/{cap}", params, to_type="reflexive")
    except AgenticError as exc:
        if exc.reason in UNREACHABLE or exc.code == "unavailable" and "unreachable" in exc.message:
            raise NotFound("candidate.context is not a Context of the instance", details={"context": ctx_id}) from exc
        raise


async def _discoverable(port, ctx_id: str, name: str) -> bool:
    """Is the Document found ready by meaning.query? The projection is refreshed by the instance after an edit, asynchronously: asked again for a
    bounded time. Needs only read (meaning.update would need control on /root)."""
    filters = [{"path": "objective.name", "op": "EQ", "value": name}, {"path": "objective.memory.state", "op": "EQ", "value": memory.READY}]
    deadline = time.monotonic() + INDEX_WAIT_S
    pause = INDEX_FIRST_S                        # the refresh usually lands within tens of milliseconds: ask soon, then less often
    while True:
        out = await port.call_capacity("/root/meaning.query", {"ctx_id": ctx_id, "ctx_mode": "strict", "filters": filters, "limit": 1}, to_type="reflexive")
        if any(r.get("name") == name for r in out.get("result") or []):
            return True
        if time.monotonic() >= deadline:
            return False
        await asyncio.sleep(pause)
        pause = min(pause * 2, INDEX_EVERY_S)


async def _restore_substance(port, ctx_id: str, name: str, content: Dict[str, Any]) -> None:
    """A ready memory whose substance file is missing, empty or not a memory is rewritten from the same candidate (section 45: confirm or
    restore); a valid substance is left as it is."""
    found, path = (await memory.read_targets(port, ctx_id, [name])).get(name, (False, None))
    if not found:
        raise EngineError("internal", "substance_unresolved", "the substance of the memory Document cannot be resolved", {"context": ctx_id, "id": name})
    try:
        if memory.check_substance(memory.read_file(path)) == content:
            return
    except (OSError, ValueError):
        pass
    memory.write_atomically(path, content)


async def _check_related(port, relations) -> None:
    """One read.meaning per Context of the relations, with the rights of the caller's route: a name that is absent, not a memory, not ready or not
    readable is relation_not_found, correctable by the pilot (agentic_memory section 92)."""
    groups: Dict[str, list] = {}
    for relation in relations:
        groups.setdefault(relation["memory"]["ctx_id"], []).append(relation)
    for ctx_id, members in groups.items():
        try:
            objectives = await memory.read_objectives(port, ctx_id, sorted({r["memory"]["name"] for r in members}))
        except AgenticError:
            objectives = {}                                   # an unreachable or unreadable Context: none of its memories is found
        for relation in members:
            found, objective = objectives.get(relation["memory"]["name"], (False, None))
            branch = memory.memory_branch({"objective": objective}) if found else None
            if branch is None or branch.get("state") != memory.READY:
                raise NotFound("a related memory is not a ready memory that can be read: name an existing memory",
                               details={"problem": "relation_not_found", "relation": relation})


def _item(out: Dict[str, Any]) -> Dict[str, Any]:
    items = out.get("result") or []
    return items[0] if items and isinstance(items[0], dict) else {}


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """Validate a memory candidate, then create, write and publish exactly one memory Document from it, and confirm its identity."""
    # --- #validate -------------------------------------------------------------------------------------------------
    candidate = (await port.call_capacity("/root/agentic/memory/memory.candidate.validate", {"candidate": params.get("candidate")}))["candidate"]
    ctx_id, name = candidate["context"], candidate["id"]

    # --- #relate: every related memory is a ready memory the caller can read; nothing of it is written --------------------
    # <brique:section id="#relate">
    await _check_related(port, candidate.get("relations") or [])

    composed = await port.call_capacity("/root/agentic/memory/memory.document.compose", {"candidate": candidate})
    fingerprint, descriptor, content = composed["candidate_hash"], composed["descriptor"], composed["substance"]

    # --- #create, or #reconcile with the Document of the same name ---------------------------------------------------
    # <brique:section id="#calls">
    # <brique:section id="#create">
    created = _item(await _reflexive(port, ctx_id, "edit.create",
                                     {"items": [{"type": "document", "name": name, "content_json": json.dumps(descriptor, ensure_ascii=False)}]}))
    state = memory.PENDING
    # <brique:section id="#reconcile">
    if not created.get("ok"):
        error = created.get("error") or {}
        if (error.get("details") or {}).get("reason") != "exists" and error.get("code") != "conflict":
            raise EngineError(error.get("code") or "internal", (error.get("details") or {}).get("reason") or "edit_create_failed",
                              error.get("message") or "the memory Document could not be created", {"context": ctx_id, "id": name})
        found, objective = (await memory.read_objectives(port, ctx_id, [name])).get(name, (False, None))
        branch = memory.memory_branch({"objective": objective}) if found else None
        if branch is None:
            raise ConsistencyError("a Document of this name exists in candidate.context and is not a memory", details={"context": ctx_id, "id": name})
        if branch.get("candidate_hash") != fingerprint:
            raise ConsistencyError("another memory of this id exists in candidate.context: choose another id", details={"context": ctx_id, "id": name})
        state = branch.get("state")                 # the same memorisation: pending is resumed, ready is confirmed
    was_created = bool(created.get("ok"))
    if state == memory.READY:                       # confirmed, unless its substance is no longer a memory: the same candidate restores it
        await _restore_substance(port, ctx_id, name, content)

    # --- #write: the path is the engine's, from the architectural identity; the file is replaced at once ----------------
    # <brique:section id="#write">
    if state != memory.READY:
        found, path = (await memory.read_targets(port, ctx_id, [name])).get(name, (False, None))
        if not found:
            raise EngineError("internal", "substance_unresolved", "the substance of the memory Document cannot be resolved", {"context": ctx_id, "id": name})
        memory.write_atomically(path, content)

        # --- #publish: ready, then indexed before ready is reported (edit.patch_meaning refreshes asynchronously) -----
        # <brique:section id="#publish">
        patched = _item(await _reflexive(port, ctx_id, "edit.patch_meaning", {"items": [{
            "type": "document", "name": name,
            "semantic_patch": {"operations": [{"op": "set", "path": ["objective", "memory", "state"], "value": memory.READY}]}}]}))
        if not patched.get("ok"):
            error = patched.get("error") or {}
            raise EngineError(error.get("code") or "internal", "publish_failed", error.get("message") or "the memory could not be marked ready",
                              {"context": ctx_id, "id": name})
        state = memory.READY

    is_indexed = await _discoverable(port, ctx_id, name)

    # --- #confirm ----------------------------------------------------------------------------------------------------
    # <brique:section id="#confirm">
    return {"memory": memory.ref_of(ctx_id, name), "state": memory.READY if is_indexed else memory.PENDING,
            "created": was_created, "indexed": is_indexed}
