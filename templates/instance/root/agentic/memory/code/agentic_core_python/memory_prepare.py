from __future__ import annotations

import asyncio
import json
from typing import Any, Dict, List

from substrate import memory
from substrate.errors import AgenticError, InvalidRequest, NotFound
from substrate.port import BriquePort, resolve_params

CAP = "memory.prepare"
PROMPT_CONTEXT, PROMPT = "/root/agentic/prompt", "memory_memorize"
SCHEMAS = ("memory_candidate", "element_ref", "memory_relation")       # the candidate, then every gabarit it refers to
DEFAULT_LIMIT = 20
DEFAULT_VOCABULARY_BYTES = 8192


# <brique:import name="/root/agentic/prompt/memory_memorize" signature="matter" resolution="engine_external">
# <brique:import name="/root/vocabulary.query" signature="capacity" resolution="engine_external">

# <brique:capacity name="memory.prepare">
# <brique:section id="#root">
async def memory_prepare(runtime, params: dict) -> dict:
    return await run(BriquePort(runtime, CAP, from_context="memory"), await resolve_params(params))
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
    """An intended Context and the elements involved become what the pilot needs to formulate a qualified memory."""
    # --- #situation --------------------------------------------------------------------------------------------------
    # <brique:section id="#situation">
    context = params.get("context")
    if not memory.valid_context(context):
        raise InvalidRequest("context is required: the absolute canonical path of the Context where the memory takes its meaning")
    elements = params.get("elements") or []
    if not isinstance(elements, list):
        raise InvalidRequest("elements must be a list of element_ref")
    elements = [memory.check_ref(e, memory.ASSOCIATION_KINDS, "an element") for e in elements]
    limit = params.get("limit") or DEFAULT_LIMIT
    vocabulary_bytes = params.get("vocabulary_bytes") or DEFAULT_VOCABULARY_BYTES
    unavailable: List[Dict[str, Any]] = []

    # --- #perceive, #disposition, #schemas, #vocabulary together -------------------------------------------------------
    # <brique:section id="#perceive">
    async def perceive():
        try:
            return await port.call_capacity(memory.PERCEIVE, {"contexts": [context], "elements": elements, "limit": limit})
        except AgenticError as exc:
            unavailable.append({"kind": "memories", "reason": exc.reason})
            return {"memories": [], "truncated": False, "unavailable": []}

    # <brique:section id="#disposition">
    async def disposition():
        try:
            return await port.matter_read_text(PROMPT_CONTEXT, PROMPT)
        except NotFound as exc:
            raise NotFound("the disposition of memorisation is missing (Matter memory_memorize of /root/agentic/prompt)") from exc

    # <brique:section id="#schemas">
    async def schemas():
        out = await port.call_capacity(f"{memory.CONTEXT}/read.meaning", {"input": [{"element_kind": "schema", "element_name": n, "sections": ["functional"]}
                                                                                   for n in SCHEMAS]}, to_type="reflexive")
        by_name = {i.get("element_name"): i for i in out.get("result") or []}
        if not (by_name.get("memory_candidate") or {}).get("ok"):
            raise NotFound("the schema memory_candidate of /root/agentic/memory is missing")
        gabarit = lambda n: _strip(((by_name.get(n) or {}).get("descriptor") or {}).get("functional") or {})   # noqa: E731
        return gabarit("memory_candidate"), {n: gabarit(n) for n in SCHEMAS[1:]}

    # <brique:section id="#vocabulary">
    async def vocabulary():
        try:
            out = await port.call_capacity("/root/vocabulary.query", {"axis": "objective", "path": "memory.meaning"}, to_type="reflexive")
        except NotFound:
            return {}, False                                         # no memory has a meaning yet: the normal first memorisation
        except AgenticError as exc:
            unavailable.append({"kind": "vocabulary", "reason": exc.reason})
            return {}, False
        value = out.get("vocabulary")
        return _bounded(value if isinstance(value, dict) else {}, vocabulary_bytes)

    # all four are asked and awaited whatever the others answer (no work left running after the answer), then the first failure in this
    # order is the answer: the same, whatever the order in which they end
    answers = await asyncio.gather(perceive(), disposition(), schemas(), vocabulary(), return_exceptions=True)
    for answer in answers:
        if isinstance(answer, BaseException):
            raise answer
    perceived, prompt, (schema, referenced), (vocab, vocab_cut) = answers

    # --- #assemble ------------------------------------------------------------------------------------------------------
    # <brique:section id="#assemble">
    return {"context": context, "elements": elements, "prompt": prompt, "schema": schema, "referenced_schemas": referenced,
            "vocabulary": vocab, "vocabulary_truncated": vocab_cut, "memories": perceived.get("memories") or [],
            "truncated": bool(perceived.get("truncated")), "unavailable": unavailable + list(perceived.get("unavailable") or []),
            "memorize": {"ref": memory.MEMORIZE, "target_type": "user"}}
