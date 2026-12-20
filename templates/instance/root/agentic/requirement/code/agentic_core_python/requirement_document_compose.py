from __future__ import annotations

from substrate import requirement
from substrate.port import resolve_params

# <brique:import name="/root/agentic/requirement/requirement.candidate.validate" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="requirement.document.compose">
# <brique:section id="#root">
async def requirement_document_compose(runtime, params):
    params = await resolve_params(params)
    candidate = requirement.check_candidate(params.get("candidate"))
    # <brique:section id="#fingerprint">
    fingerprint = requirement.candidate_hash(candidate)
    # <brique:section id="#canonical_associations">
    # <brique:section id="#descriptor">
    descriptor = requirement.descriptor(candidate, fingerprint)
    # <brique:section id="#substance">
    content = requirement.substance(candidate)
    return {"candidate_hash": fingerprint, "descriptor": descriptor, "substance": content}
# </brique:capacity>
