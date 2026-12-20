from __future__ import annotations

from typing import Any, Dict, List

from substrate.continuity_relations import _clean_structure, _clean_cursors
from substrate.errors import AgenticError, ConsistencyError, NotFound, Refused
from substrate.ids import check_continuity_id, matter_ids
from substrate.port import BriquePort, resolve_params

CAP = "continuity.delete"
CURSORS = "reading_cursors"      # the Matter of reading.mark: where each reader has read up to in each conversation


# <brique:import name="/root/agentic/reading_cursors" signature="matter" resolution="engine_external">

# <brique:import name="/root/agentic/continuity/continuity.unlink" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/continuity/continuity.remove_owned" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="continuity.delete">
# <brique:section id="#root">
async def continuity_delete(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="continuity"), await resolve_params(params))      # a large parameter arrives as a transit reference
# </brique:capacity>


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """A cascade deletion walks a whole tree: acknowledged as long-running."""
    async with port.keepalive():
        return await _run(port, params)


async def _run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """Recoverable multi-Matter operation.

    Order: children, parent relation, Structure reference, runtime, mailbox, journal, continuity (the header) LAST.
    Every step treats "already absent / already clean" as an idempotent success, and the
    absence of the continuity Matter marks completion. No lock is held across the recursive
    call on a child, and the parent state is read again when the call returns.
    """
    # <brique:section id="#prepare">
    # The control protocol in mailbox.send and pilot.activate decides when
    # to invoke this Capacity. Every direct invocation executes immediately.
    cid = check_continuity_id(params.get("continuity_id"))
    cascade = bool(params.get("cascade", False))
    ids = matter_ids(cid)

    # --- #lineage: a continuity that belongs to a chain of successions goes with its whole lineage, or not at all
    if await port.matter_exists(ids.continuity):
        head = (await port.matter_read(ids.continuity)).content
        if head.get("successor_id") or head.get("predecessor_id"):
            if not cascade:
                raise Refused("the continuity belongs to a lineage of successions: delete it with cascade, which removes the whole lineage",
                              details={"continuity_id": cid, "predecessor_id": head.get("predecessor_id"), "successor_id": head.get("successor_id")})
            members = await _lineage_members(port, cid, head)
            deleted_members: List[str] = []
            for member in members:                        # newest first; cid last
                deleted_members.append(member)
                await _delete_one(port, member, True)
            result = await _delete_one(port, cid, True)
            result["deleted_children"] = deleted_members + result.get("deleted_children", [])
            return result
    return await _delete_one(port, cid, cascade)


async def _lineage_members(port, cid: str, head: Dict[str, Any]) -> List[str]:
    """Every other member of the lineage, newest generation first."""
    found: Dict[str, int] = {}
    node, steps = head, 0
    while node.get("predecessor_id") and steps < 10_000:       # backwards
        previous = node["predecessor_id"]
        if previous in found or not await port.matter_exists(matter_ids(previous).continuity):
            break
        node = (await port.matter_read(matter_ids(previous).continuity)).content
        found[previous] = int(node.get("generation", 0))
        steps += 1
    node, steps = head, 0
    while node.get("successor_id") and steps < 10_000:         # forwards
        following = node["successor_id"]
        if following in found or not await port.matter_exists(matter_ids(following).continuity):
            break
        node = (await port.matter_read(matter_ids(following).continuity)).content
        found[following] = int(node.get("generation", 0))
        steps += 1
    found.pop(cid, None)
    return sorted(found, key=lambda m: -found[m])


async def _delete_one(port, cid: str, cascade: bool) -> Dict[str, Any]:
    # <brique:section id="#derive_matter_ids">
    ids = matter_ids(cid)

    if not await port.matter_exists(ids.continuity):
        # fully deleted, or a leftover of an interrupted deletion: finish it, deleted stays False
        await _clean_cursors(port, cid)
        await port.call_capacity("/root/agentic/continuity/continuity.remove_owned", {"continuity_id": cid})
        await _clean_structure(port, ids)
        return {"continuity_id": cid, "deleted": False, "cascade": cascade, "detached_children": [], "deleted_children": []}

    state = (await port.matter_read(ids.continuity)).content
    # the owned bundle must be coherent before anything is removed
    for owned in (ids.mailbox, ids.runtime):
        if await port.matter_exists(owned):
            if (await port.matter_read(owned)).content.get("continuity_id") != cid:
                raise ConsistencyError(f"{owned} does not belong to continuity {cid}", details={"matter_id": owned})
    if state.get("id") != cid:
        raise ConsistencyError("the continuity Matter carries another identity", details={"continuity_id": cid})
    # <brique:section id="#relations">
    children: List[str] = list(state.get("children", []))
    parent_id = state.get("parent_id")

    unlinked = await port.call_capacity("/root/agentic/continuity/continuity.unlink", {"continuity_id": cid, "cascade": cascade, "children": children, "parent_id": parent_id})
    detached, deleted_children = unlinked["detached_children"], unlinked["deleted_children"]
    # --- #delete_owned_state: runtime, mailbox, journal, continuity (the header) last ------------
    await port.call_capacity("/root/agentic/continuity/continuity.remove_owned", {"continuity_id": cid})
    # <brique:section id="#settle">
    return {"continuity_id": cid, "deleted": True, "cascade": cascade, "detached_children": detached, "deleted_children": deleted_children}
