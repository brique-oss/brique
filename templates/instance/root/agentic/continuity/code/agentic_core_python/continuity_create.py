from __future__ import annotations

from typing import Any, Dict

from substrate.cas import patch_matter, patch_structure
from substrate.ids import STRUCTURE_ID, matter_ids
from substrate.port import BriquePort, resolve_params
from substrate.states import structure_reference

CAP = "continuity.create"


# <brique:import name="/root/agentic/continuity/continuity.materialize" signature="capacity" resolution="wrapper_internal">

# <brique:capacity name="continuity.create">
# <brique:section id="#root">
async def continuity_create(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="continuity"), await resolve_params(params))      # a large parameter arrives as a transit reference
# </brique:capacity>


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """Recoverable multi-Matter operation. Order: journal, continuity (the header, which references the journal), mailbox,
    runtime, parent, Structure.

    Each step accepts "already realized in the expected state" as an idempotent success and
    fails with a consistency failure when the existing Matter or relation contradicts the request.
    """
    materialized = await port.call_capacity("/root/agentic/continuity/continuity.materialize", params)
    cid, parent_id, created = materialized["continuity_id"], materialized["parent_id"], materialized["created"]
    ids = matter_ids(cid)

    # --- #relate: parent relation, then Structure relation --------------------------
    # <brique:section id="#relate">
    # <brique:section id="#parent_relation">
    if parent_id is not None:
        child_marker = cid
        created = await patch_matter(port, matter_ids(parent_id).continuity,
                                     # <brique:section id="#derive_parent_content">
                                     lambda f: [] if child_marker in f.get("children", []) else [{"op": "add", "path": ["children"], "value": child_marker}],
                                     continuity_id=parent_id) or created
    # <brique:section id="#structure_relation">
    reference = structure_reference(ids.continuity)
    created = await patch_structure(port, STRUCTURE_ID,
                                    lambda f: [] if reference in f.get("items", []) else [{"op": "add", "path": ["functional", "items"], "value": reference}]) or created
    # <brique:section id="#settle">
    return {"continuity_id": cid, "created": created}

