from __future__ import annotations

from substrate import requirement
from substrate.port import resolve_params

# <brique:capacity name="requirement.candidate.validate">
# <brique:section id="#root">
async def requirement_candidate_validate(runtime, params):
    params = await resolve_params(params)
    return {"candidate": requirement.check_candidate(params.get("candidate"))}
# </brique:capacity>
