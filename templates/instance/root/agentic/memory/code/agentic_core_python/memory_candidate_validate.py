from __future__ import annotations

from substrate import memory
from substrate.port import resolve_params

# <brique:capacity name="memory.candidate.validate">
# <brique:section id="#root">
async def memory_candidate_validate(runtime, params):
    params = await resolve_params(params)
    return {"candidate": memory.check_candidate(params.get("candidate"))}
# </brique:capacity>
