"""What the requirement capacities share (root/agentic/requirement/document/agentic_requirement.md): the validation of a candidate and of a
resolution, the descriptor and substance of a Requirement Document.

A Requirement is a Document of the Context responsible for the need: descriptor document/<name>.json, substance document/<name>.requirement
(JSON: evocation, description, requirement, written once). Its objective.requirement branch carries its publication (state), its satisfaction
(status), the engine identities of the elements it concerns, the fingerprint of its candidate, its free meanings and, once closed, its
resolution.

The generic services are those of the memory substrate, reused as they are: the rule of a name and of a Context path, the element_ref and its
engine identity, the check of nested meanings, the batched reflexive reads on the Documents of one Context, the files of a substance. Nothing
of the domain of memory is shared.
"""
from __future__ import annotations

import asyncio
import hashlib
import json
import time
from typing import Any, Dict, List, Optional

from . import memory
from .errors import AgenticError, InvalidRequest, NotFound

CONTEXT = "/root/agentic/requirement"      # the subcontext of the requirement capacities, served by the wrappers of /root/agentic
PREPARE, EMIT, PERCEIVE, READ, RESOLVE = (f"{CONTEXT}/requirement.prepare", f"{CONTEXT}/requirement.emit", f"{CONTEXT}/requirement.perceive",
                                          f"{CONTEXT}/requirement.read", f"{CONTEXT}/requirement.resolve")
CAPACITIES = (PREPARE, EMIT, PERCEIVE, READ, RESOLVE)
READ_DEPTHS = ("evocation", "description", "full")
ELEMENT_KINDS = memory.ELEMENT_KINDS                       # capacity, matter, document, schema, structure: existing elements only
PENDING, READY = "pending", "ready"
OPEN, SATISFIED, OBSOLETE = "open", "satisfied", "obsolete"
STATUSES = (OPEN, SATISFIED, OBSOLETE)
TERMINAL = (SATISFIED, OBSOLETE)
EXTENSION = ".requirement"
NEED_TEXTS = ("situation", "need", "purpose")
NEED_LISTS = ("constraints", "expected_results")
MAX_EVOCATION = 400
UNREACHABLE = ("context_unreachable", "unknown_context", "context_not_found")


def _text(value: Any) -> bool:
    return isinstance(value, str) and bool(value.strip())


def _texts(value: Any, what: str, *, non_empty: bool) -> List[str]:
    if not isinstance(value, list) or any(not _text(v) for v in value):
        raise InvalidRequest(f"{what} must be a list of non-empty strings")
    if non_empty and not value:
        raise InvalidRequest(f"{what} must not be empty")
    return list(value)


def check_need(value: Any) -> Dict[str, Any]:
    """The need of a candidate: situation, need and purpose non-empty texts, constraints a list (possibly empty), expected_results a non-empty one."""
    if not isinstance(value, dict):
        raise InvalidRequest("candidate.requirement must be an object { situation, need, purpose, constraints, expected_results }")
    missing = [k for k in NEED_TEXTS + NEED_LISTS if k not in value]
    if missing:
        raise InvalidRequest("candidate.requirement is missing " + ", ".join(missing), details={"missing": missing})
    for key in NEED_TEXTS:
        if not _text(value[key]):
            raise InvalidRequest(f"candidate.requirement.{key} must be a non-empty string")
    return {"situation": value["situation"], "need": value["need"], "purpose": value["purpose"],
            "constraints": _texts(value["constraints"], "candidate.requirement.constraints", non_empty=False),
            "expected_results": _texts(value["expected_results"], "candidate.requirement.expected_results", non_empty=True)}


def check_candidate(candidate: Any) -> Dict[str, Any]:
    """The candidate, validated against requirement_candidate (sections #validate of requirement.emit). Structural only: never a proof that
    the need is real."""
    # /root/agentic/requirement/requirement.candidate.validate
    # <brique:section id="#structure">
    if not isinstance(candidate, dict):
        raise InvalidRequest("candidate is required: a requirement_candidate object")
    missing = [k for k in ("id", "context", "evocation", "description", "requirement", "semantic") if k not in candidate]
    if missing:
        raise InvalidRequest("candidate is missing " + ", ".join(missing), details={"missing": missing})
    # /root/agentic/requirement/requirement.candidate.validate
    # <brique:section id="#identity">
    if not memory.valid_name(candidate["id"]):
        raise InvalidRequest("candidate.id is not a valid Brique name: lowercase letters, digits, '.', '_' and '-'", details={"id": candidate["id"]})
    # /root/agentic/requirement/requirement.candidate.validate
    # <brique:section id="#context">
    # The Context is resolved by edit.create in the Capacity.
    if not memory.valid_context(candidate["context"]):
        raise InvalidRequest("candidate.context must be an absolute canonical Context path (/root/...)", details={"context": candidate["context"]})
    for key in ("evocation", "description"):
        if not _text(candidate[key]):
            raise InvalidRequest(f"candidate.{key} must be a non-empty string")
    if "\n" in candidate["evocation"] or len(candidate["evocation"]) > MAX_EVOCATION:
        raise InvalidRequest(f"candidate.evocation is one short line (at most {MAX_EVOCATION} characters)")
    need = check_need(candidate["requirement"])
    # /root/agentic/requirement/requirement.candidate.validate
    # <brique:section id="#associations">
    associations = candidate.get("associations") or []
    if not isinstance(associations, list):
        raise InvalidRequest("candidate.associations must be a list of element_ref")
    refs = [memory.check_ref(a, ELEMENT_KINDS, "an association") for a in associations]
    # /root/agentic/requirement/requirement.candidate.validate
    # <brique:section id="#semantic">
    if not isinstance(candidate["semantic"], dict):
        raise InvalidRequest("candidate.semantic must be an object of nested meanings")
    memory._check_semantic(candidate["semantic"], "semantic")
    return {"id": candidate["id"], "context": candidate["context"], "evocation": candidate["evocation"].strip(),
            "description": candidate["description"], "requirement": need, "associations": refs, "semantic": candidate["semantic"]}


def candidate_hash(candidate: Dict[str, Any]) -> str:
    """SHA-256 of the canonical candidate, its associations as sorted engine identities (the canonicalisation of a memory candidate)."""
    canonical = dict(candidate, associations=memory.associated_ids(candidate["associations"]))
    return hashlib.sha256(json.dumps(canonical, sort_keys=True, ensure_ascii=False, separators=(",", ":")).encode()).hexdigest()


def descriptor(candidate: Dict[str, Any], fingerprint: str) -> Dict[str, Any]:
    """The requirement_document descriptor of a validated candidate: pending and open."""
    name = candidate["id"]
    return {"brique": {"kind": "document", "file": f"document/{name}{EXTENSION}", "ref": ""},
            "objective": {"name": name, "description": candidate["evocation"],
                          "requirement": {"state": PENDING, "status": OPEN, "associated_element_id": memory.associated_ids(candidate["associations"]),
                                          "candidate_hash": fingerprint, "meaning": candidate["semantic"]}},
            "functional": {"content_kind": "json", "source_kind": "local", "mime_type": "application/json"},
            "subjective": {}}


def substance(candidate: Dict[str, Any]) -> Dict[str, Any]:
    return {"evocation": candidate["evocation"], "description": candidate["description"], "requirement": candidate["requirement"]}


def check_substance(raw: str) -> Dict[str, Any]:
    """A requirement_substance decoded from its file, or ValueError."""
    if not raw.strip():
        raise ValueError("the substance is empty")
    value = json.loads(raw)
    if (not isinstance(value, dict) or not isinstance(value.get("evocation"), str) or not isinstance(value.get("description"), str)
            or not isinstance(value.get("requirement"), dict)):
        raise ValueError("the substance does not hold evocation, description and requirement")
    return {"evocation": value["evocation"], "description": value["description"], "requirement": value["requirement"]}


def branch_of(objective: Any) -> Optional[Dict[str, Any]]:
    """The objective.requirement branch of a descriptor's objective section, or None: the Document is not a Requirement."""
    branch = objective.get("requirement") if isinstance(objective, dict) else None
    return branch if isinstance(branch, dict) else None


def check_resolution(status: Any, resolution: Any) -> Dict[str, Any]:
    """A terminal status and a resolution { description, elements }: the value requirement.resolve records."""
    if status not in TERMINAL:
        raise InvalidRequest("status must be satisfied or obsolete", details={"status": status})
    if not isinstance(resolution, dict):
        raise InvalidRequest("resolution is required: { description, elements }")
    if not _text(resolution.get("description")):
        raise InvalidRequest("resolution.description must be a non-empty string")
    elements = resolution.get("elements") or []
    if not isinstance(elements, list):
        raise InvalidRequest("resolution.elements must be a list of element_ref")
    refs = [memory.check_ref(e, ELEMENT_KINDS, "a resolution element") for e in elements]
    return {"description": resolution["description"], "resolved_element_id": memory.associated_ids(refs)}


# ---------------------------------------------------------------- reflexive calls on the Document of one Requirement
async def reflexive(port, ctx_id: str, cap: str, params: Dict[str, Any]) -> Dict[str, Any]:
    """A reflexive call on the Context of the Requirement: a Context the engine cannot reach is not_found, any other error is the engine's."""
    try:
        return await port.call_capacity(f"{ctx_id}/{cap}", params, to_type="reflexive")
    except AgenticError as exc:
        if exc.reason in UNREACHABLE:          # the reason decides, never the words of the message (review X3-10)
            raise NotFound("the Context of the Requirement is not a Context of the instance", details={"context": ctx_id}) from exc
        raise


async def discoverable(port, ctx_id: str, name: str, path: str, value: str, wait_s: float, first_s: float, every_s: float) -> bool:
    """Is the Document found by meaning.query with this value at path? The projection is refreshed by the instance after an edit,
    asynchronously: asked again for a bounded time. Needs only read (meaning.update would need control on /root)."""
    filters = [{"path": "objective.name", "op": "EQ", "value": name}, {"path": path, "op": "EQ", "value": value}]
    deadline = time.monotonic() + wait_s
    pause = first_s                              # the refresh usually lands within tens of milliseconds: ask soon, then less often
    while True:
        out = await port.call_capacity("/root/meaning.query", {"ctx_id": ctx_id, "ctx_mode": "strict", "filters": filters, "limit": 1}, to_type="reflexive")
        if any(r.get("name") == name for r in out.get("result") or []):
            return True
        if time.monotonic() >= deadline:
            return False
        await asyncio.sleep(pause)
        pause = min(pause * 2, every_s)


def item(out: Dict[str, Any]) -> Dict[str, Any]:
    items = out.get("result") or []
    return items[0] if items and isinstance(items[0], dict) else {}
