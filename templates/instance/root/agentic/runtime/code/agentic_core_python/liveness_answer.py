from __future__ import annotations

from typing import Any, Dict

from substrate import liveness
from substrate.errors import InvalidRequest
from substrate.ids import check_continuity_id
from substrate.port import BriquePort, resolve_params

CAP = "liveness"      # bound as liveness.<the name of this wrapper>: each wrapper answers for its own runs


# <brique:capacity name="liveness.agentic_core_python">
# <brique:section id="#root">
async def liveness_answer(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, f"{CAP}.{getattr(runtime, 'wrapper_name', '')}", from_context="runtime"), await resolve_params(params))
# </brique:capacity>


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """Is this run alive in this wrapper? Asked by the other wrapper of /root/agentic before it takes a continuity over as an orphan."""
    cid = check_continuity_id(params.get("continuity_id"))
    run_id = params.get("run_id")
    if not isinstance(run_id, str) or not run_id:
        raise InvalidRequest("run_id is required")
    return {"continuity_id": cid, "run_id": run_id, "live": liveness.is_live(cid, run_id)}
