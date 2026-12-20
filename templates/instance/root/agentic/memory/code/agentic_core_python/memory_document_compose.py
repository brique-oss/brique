from __future__ import annotations

from substrate import memory
from substrate.port import resolve_params

# <brique:import name="/root/agentic/memory/memory.candidate.validate" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="memory.document.compose">
# <brique:section id="#root">
async def memory_document_compose(runtime, params):
    params = await resolve_params(params)
    candidate = memory.check_candidate(params.get("candidate"))
    # <brique:section id="#fingerprint">
    fingerprint = memory.candidate_hash(candidate)
    # <brique:section id="#canonical_associations">
    # <brique:section id="#canonical_relations">
    # <brique:section id="#descriptor">
    descriptor = memory.descriptor(candidate, fingerprint)
    # <brique:section id="#substance">
    content = memory.substance(candidate)
    return {"candidate_hash": fingerprint, "descriptor": descriptor, "substance": content}
# </brique:capacity>
