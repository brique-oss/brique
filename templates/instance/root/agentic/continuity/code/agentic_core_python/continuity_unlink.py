from typing import Any, Dict, List

from substrate.cas import patch_matter
from substrate.continuity_relations import _clean_structure, _clean_cursors
from substrate.errors import Refused
from substrate.ids import CONTEXT, check_continuity_id, matter_ids
from substrate.port import BriquePort, resolve_params

CAP = "continuity.unlink"

# <brique:import name="/root/agentic/continuity/continuity.delete" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="continuity.unlink">
# <brique:section id="#root">
async def continuity_unlink(runtime, params):
    port = BriquePort(runtime, CAP, from_context="continuity")
    async with port.keepalive():
        return await run(port, await resolve_params(params))
# </brique:capacity>


async def run(port, params):
    if not port.called_by(f"{CONTEXT}/continuity", "continuity.delete"):
        raise Refused("continuity.unlink requires the continuity.delete protocol")
    cid = check_continuity_id(params.get("continuity_id"))
    ids = matter_ids(cid)
    cascade, children, parent_id = params["cascade"], params["children"], params["parent_id"]
    detached: List[str] = []
    deleted_children: List[str] = []

    # --- #children -------------------------------------------------------------------
    # <brique:section id="#children">
    for child in children:
        if cascade:
            # <brique:section id="#cascade">
            result = await port.call_capacity(f"{CONTEXT}/continuity/continuity.delete", {"continuity_id": child, "cascade": True})
            deleted_children.append(child)
            deleted_children.extend(result.get("deleted_children", []))
        else:
            # <brique:section id="#detach">
            child_matter = matter_ids(child).continuity
            if not await port.matter_exists(child_matter):
                continue
            await patch_matter(port, child_matter,
                               # <brique:section id="#derive_child_content">
                               lambda f: [{"op": "delete", "path": ["parent_id"]}] if f.get("parent_id") == cid else [],
                               continuity_id=child)
            detached.append(child)

    # --- #clean_relations --------------------------------------------------------------
    # <brique:section id="#clean_relations">
    # <brique:section id="#parent">
    if parent_id:
        parent_matter = matter_ids(parent_id).continuity
        if await port.matter_exists(parent_matter):
            await patch_matter(port, parent_matter,
                               # <brique:section id="#derive_parent_content">
                               lambda f: [{"op": "remove", "path": ["children"], "value": cid}] if cid in f.get("children", []) else [],
                               continuity_id=parent_id)
    # <brique:section id="#structures">
    await _clean_structure(port, ids)
    await _clean_cursors(port, cid)

    return {"detached_children": detached, "deleted_children": deleted_children}
