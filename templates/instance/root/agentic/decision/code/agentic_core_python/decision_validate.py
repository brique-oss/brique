from __future__ import annotations

import copy
from typing import Any, Dict, List, Optional

from substrate import remote
from substrate.errors import InvalidRequest
from substrate.ids import new_id
from substrate.port import resolve_params
from substrate.schemas import validate_value

CAP = "decision.validate"
MAX_INTENTIONS = 32         # per pilot output (/root/agentic/decision/schema/pilot_output, max_count): each awaited one takes a task, or a thread of the Rust core's pool


# <brique:capacity name="decision.validate">
# <brique:section id="#root">
async def decision_validate(runtime, params):
    values = await resolve_params(params)
    return {"output": validate_output(values["output"], set(values["used_intention_ids"]), values["instances"])}
# </brique:capacity>


def validate_output(output: Any, used_intention_ids: Optional[set] = None, instances: Optional[List[str]] = None) -> Dict[str, Any]:
    """Complete validation before any effect. Returns the normalized output or raises InvalidRequest."""
    if not isinstance(output, dict):
        raise InvalidRequest("the pilot output is not a structured object")
    out = copy.deepcopy(output)
    if not out:
        raise InvalidRequest("an empty pilot output is invalid: answer with at least one message to the person, for example "
                             '{"messages": [{"to": "user:1", "kind": "user", "content": "<what you say>"}]}, or with an intention, or a succession')
    errors: List[str] = []
    intentions = out.get("intentions") or []
    if isinstance(intentions, list) and len(intentions) > MAX_INTENTIONS:
        errors.append(f"at most {MAX_INTENTIONS} intentions per output, got {len(intentions)}: split the work over several turns")
    by_id = {}
    for it in intentions:
        if isinstance(it, dict):
            if it.get("id") in by_id:
                errors.append(f"duplicate intention id {it.get('id')!r}")
            if it.get("id") in (used_intention_ids or ()):
                errors.append(f"intention id {it.get('id')!r} was already used in this continuity; choose a new id")
            by_id[it.get("id")] = it
    if out.get("projection_request") and (intentions or out.get("wait_group") or out.get("messages")):
        errors.append("projection_request is exclusive with intentions, wait_group and messages")
    succession = out.get("succession")
    if succession is not None:
        summary = succession.get("summary") if isinstance(succession, dict) else None
        if not (isinstance(summary, (str, dict)) and summary):
            errors.append("succession needs a non-empty summary")
        if intentions or out.get("wait_group") or out.get("messages") or out.get("projection_request"):
            errors.append("succession is exclusive with intentions, wait_group, messages and projection_request")
    group = out.get("wait_group")
    if isinstance(group, dict):
        group.setdefault("id", new_id("wg"))
        group.setdefault("received", [])
        group.setdefault("status", "waiting")
        if not group.get("expected"):
            # by default a wait group waits for what the same output awaits: the model need not list the ids it already wrote
            group["expected"] = [{"type": "intention", "ref": it["id"]} for it in intentions if isinstance(it, dict) and it.get("await_response") is True]
        if group.get("condition") == "n_of_m" and not isinstance(group.get("n"), int):
            errors.append("n_of_m needs an integer n")
        if group.get("condition") == "n_of_m" and isinstance(group.get("n"), int) and group["n"] > len(group.get("expected") or []):
            errors.append("n exceeds the number of expected items")
        if not group.get("expected"):
            errors.append("a wait_group needs at least one expected item")
        for item in group.get("expected") or []:
            if not isinstance(item, dict):
                continue
            if item.get("type") == "intention":
                target = by_id.get(item.get("ref"))
                if target is None:
                    errors.append(f"expected intention {item.get('ref')!r} is absent from the same output")
                elif target.get("await_response") is not True:
                    errors.append(f"expected intention {item.get('ref')!r} has await_response false")
                item.setdefault("correlation", {"intention_id": item.get("ref")})
            elif item.get("type") == "continuity" and not item.get("correlation"):
                item["correlation"] = {"continuity_id": item.get("ref")}    # a delegated continuity answers under its lineage id
            elif not item.get("correlation"):
                errors.append(f"expected {item.get('ref')!r} needs a correlation")
    for it in intentions:
        if isinstance(it, dict):
            if not isinstance(it.get("await_response"), bool):
                errors.append(f"intention {it.get('id')!r}: await_response must be a boolean")
            target = it.get("target_capacity")
            if not (isinstance(target, str) and target.startswith("/root/") and len(target) > len("/root/")):
                errors.append(f"intention {it.get('id')!r}: target_capacity must be an absolute reference under /root/")
            wrong_instance = remote.instance_error(it, list(instances or []))      # a Capacity pilot (no instances): local only
            if wrong_instance:
                errors.append(f"intention {it.get('id')!r}: {wrong_instance}")
            if it.get("target_type", "user") not in ("user", "matter", "reflexive", "execution", "control"):
                errors.append(f"intention {it.get('id')!r}: unknown target_type")
    try:
        validate_value("pilot_output", out)
    except InvalidRequest as exc:
        errors.extend(exc.details.get("errors", [exc.message]))
    if errors:
        raise InvalidRequest("invalid pilot output: " + "; ".join(errors[:8]), details={"errors": errors})
    return out
