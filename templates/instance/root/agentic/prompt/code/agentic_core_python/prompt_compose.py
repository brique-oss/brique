"""The explicit initial disposition of a Matter pilot (/root/agentic/prompt/document/prompt_composition).

A pilot_definition with prompt_matters composes its disposition from those text Matters, in their order, joined by a blank line, then its
prompt when that is a non-empty string. Resolved once per effective activation (and again after set_pilot), never written back. A
malformed list or an unreadable Matter is a ConfigurationError that names the index, the context and the matter_id.
"""
from __future__ import annotations

import posixpath
from typing import Any, Dict, List, Optional

from substrate.errors import AgenticError, ConfigurationError
from substrate.port import BriquePort, resolve_params

SEPARATOR = "\n\n"                # the separator of the prompt parts of pilot.infer
FIELD = "prompt_matters"


def _canonical_context(value: Any) -> bool:
    return (isinstance(value, str) and value.startswith("/root") and "*" not in value and "\\" not in value
            and posixpath.normpath(value) == value and (value == "/root" or value.startswith("/root/")))


def _valid_id(value: Any) -> bool:
    return isinstance(value, str) and value != "" and value == value.strip() and "/" not in value and "\\" not in value and ".." not in value


def _fail(message: str, index: Optional[int] = None, ref: Any = None, reason: str = "invalid_prompt_matters", **extra) -> ConfigurationError:
    details: Dict[str, Any] = {"problem": reason}
    if index is not None:
        details["index"] = index
    if isinstance(ref, dict):
        details.update(context=ref.get("context"), matter_id=ref.get("id"))
    details.update(extra)
    return ConfigurationError(message, details=details)


def _where(index: int, ref: Any) -> str:
    """The coordinates of a reference as given, even a malformed one."""
    if isinstance(ref, dict) and ("context" in ref or "id" in ref):
        return f"prompt_matters[{index}] (context {ref.get('context')!r}, id {ref.get('id')!r})"
    return f"prompt_matters[{index}]"


def references(pilot: Dict[str, Any]) -> Optional[List[Dict[str, str]]]:
    """The prompt_matters of a pilot_definition, checked, or None when the field is absent (the legacy disposition)."""
    if FIELD not in pilot:
        return None
    value = pilot[FIELD]
    if not isinstance(value, list) or not value:
        raise _fail("prompt_matters must be a non-empty list of { context, id }")
    prompt = pilot.get("prompt")
    if prompt is not None and not isinstance(prompt, str):
        raise _fail("with prompt_matters, prompt is optional and, when given, a string")
    out, seen = [], set()
    for index, ref in enumerate(value):
        if not isinstance(ref, dict) or set(ref) != {"context", "id"}:
            raise _fail(f"{_where(index, ref)} must be exactly {{ context, id }}", index, ref)
        if not _canonical_context(ref["context"]) or not _valid_id(ref["id"]):
            raise _fail(f"{_where(index, ref)} needs a canonical absolute context and a matter id", index, ref)
        key = (ref["context"], ref["id"])
        if key in seen:
            raise _fail(f"prompt_matters[{index}] ({ref['context']}/{ref['id']}) is listed twice", index, ref)
        seen.add(key)
        out.append({"context": ref["context"], "id": ref["id"]})
    return out


async def compose(port, pilot: Dict[str, Any]) -> Optional[str]:
    """The composed disposition of a pilot_definition, or None for the legacy one. Each substance is read verbatim through the port."""
    refs = references(pilot)
    if refs is None:
        return None
    parts = []
    for index, ref in enumerate(refs):
        try:
            text = await port.matter_read_text(ref["context"], ref["id"])
        except AgenticError as exc:
            raise _fail(f"prompt_matters[{index}] ({ref['context']}/{ref['id']}) cannot be read: {exc.message}", index, ref,
                        "prompt_matter_unreadable", cause=exc.reason) from exc
        if not isinstance(text, str) or not text.strip():
            raise _fail(f"prompt_matters[{index}] ({ref['context']}/{ref['id']}) is empty", index, ref, "prompt_matter_empty")
        parts.append(text)
    prompt = pilot.get("prompt")
    if isinstance(prompt, str) and prompt:          # a non-empty string, as it is (prompt_composition section 2)
        parts.append(prompt)
    return SEPARATOR.join(parts)


CAP = "prompt.compose"

# <brique:capacity name="prompt.compose">
# <brique:section id="#root">
async def prompt_compose(runtime, params):
    port = BriquePort(runtime, CAP, from_context="prompt")
    return {"disposition": await compose(port, await resolve_params(params))}
# </brique:capacity>
