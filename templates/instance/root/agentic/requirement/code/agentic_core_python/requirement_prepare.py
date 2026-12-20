from __future__ import annotations

import asyncio
import json
from typing import Any, Dict, List

from substrate import memory, requirement
from substrate.errors import AgenticError, InvalidRequest, NotFound
from substrate.port import BriquePort, resolve_params

CAP = "requirement.prepare"
PROMPT_CONTEXT, PROMPT = "/root/agentic/prompt", "requirement_emit"
SCHEMAS = ("requirement_candidate", "element_ref")
DEFAULT_LIMIT = 20
DEFAULT_VOCABULARY_BYTES = 8192


# <brique:import name="/root/agentic/prompt/requirement_emit" signature="matter" resolution="engine_external">
# <brique:import name="/root/vocabulary.query" signature="capacity" resolution="engine_external">

# <brique:capacity name="requirement.prepare">
# <brique:section id="#root">
async def requirement_prepare(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="requirement"), await resolve_params(params))
# </brique:capacity>


def _strip(value: Any) -> Any:
    """A gabarit as the pilot reads it: without the documentation keys that only explain it."""
    if isinstance(value, dict):
        return {k: _strip(v) for k, v in value.items() if not k.startswith("_")}
    return value


def _bounded(vocabulary: Dict[str, Any], limit: int):
    """The vocabulary cut to its bound, whole branches first, the cut said: never a partial view presented as complete."""
    if len(json.dumps(vocabulary, ensure_ascii=False).encode()) <= limit:
        return vocabulary, False
    kept: Dict[str, Any] = {}
    for key in sorted(vocabulary):
        trial = dict(kept, **{key: vocabulary[key]})
        if len(json.dumps(trial, ensure_ascii=False).encode()) > limit:
            break
        kept = trial
    return kept, True


async def run(port, params: Dict[str, Any]) -> Dict[str, Any]:
    """An intended Context and the elements involved become what the pilot needs to formulate a Requirement."""
    # --- #situation --------------------------------------------------------------------------------------------------
    # <brique:section id="#situation">
    context = params.get("context")
    if not memory.valid_context(context):
        raise InvalidRequest("context is required: the absolute canonical path of the Context responsible for the need")
    elements = params.get("elements") or []
    if not isinstance(elements, list):
        raise InvalidRequest("elements must be a list of element_ref")
    elements = [memory.check_ref(e, requirement.ELEMENT_KINDS, "an element") for e in elements]
    limit = params.get("limit") or DEFAULT_LIMIT
    vocabulary_bytes = params.get("vocabulary_bytes") or DEFAULT_VOCABULARY_BYTES
    unavailable: List[Dict[str, Any]] = []

    # --- #perceive, #disposition, #schemas, #vocabulary together -------------------------------------------------------
    # <brique:section id="#perceive">
    async def perceive():
        try:
            return await port.call_capacity(requirement.PERCEIVE, {"contexts": [context], "elements": elements, "status": [requirement.OPEN],
                                                                   "limit": limit})
        except AgenticError as exc:
            unavailable.append({"kind": "requirements", "reason": exc.reason})
            return {"requirements": [], "truncated": False, "unavailable": []}

    # <brique:section id="#disposition">
    async def disposition():
        try:
            return await port.matter_read_text(PROMPT_CONTEXT, PROMPT)
        except NotFound as exc:
            raise NotFound("the disposition of formulation is missing (Matter requirement_emit of /root/agentic/prompt)") from exc

    # <brique:section id="#schemas">
    async def schemas():
        out = await port.call_capacity(f"{requirement.CONTEXT}/read.meaning", {"input": [{"element_kind": "schema", "element_name": n, "sections": ["functional"]}
                                                                                        for n in SCHEMAS]}, to_type="reflexive")
        by_name = {i.get("element_name"): i for i in out.get("result") or []}
        if not (by_name.get("requirement_candidate") or {}).get("ok"):
            raise NotFound("the schema requirement_candidate of /root/agentic/requirement is missing")
        gabarit = lambda n: _strip(((by_name.get(n) or {}).get("descriptor") or {}).get("functional") or {})   # noqa: E731
        return gabarit("requirement_candidate"), {"element_ref": gabarit("element_ref")}

    # <brique:section id="#vocabulary">
    async def vocabulary():
        try:
            out = await port.call_capacity("/root/vocabulary.query", {"axis": "objective", "path": "requirement.meaning"}, to_type="reflexive")
        except NotFound:
            return {}, False                                         # no Requirement has a meaning yet: the normal first emission
        except AgenticError as exc:
            unavailable.append({"kind": "vocabulary", "reason": exc.reason})
            return {}, False
        value = out.get("vocabulary")
        return _bounded(value if isinstance(value, dict) else {}, vocabulary_bytes)

    perceived, prompt, (schema, referenced), (vocab, vocab_cut) = await asyncio.gather(perceive(), disposition(), schemas(), vocabulary())

    # --- #assemble ------------------------------------------------------------------------------------------------------
    # <brique:section id="#assemble">
    return {"context": context, "elements": elements, "prompt": prompt, "schema": schema, "referenced_schemas": referenced,
            "vocabulary": vocab, "vocabulary_truncated": vocab_cut, "requirements": perceived.get("requirements") or [],
            "truncated": bool(perceived.get("truncated")), "unavailable": unavailable + list(perceived.get("unavailable") or []),
            "emit": {"ref": requirement.EMIT, "target_type": "user"}}
