from __future__ import annotations

import copy
from typing import Any, Dict, List, Optional

from substrate import memory
from substrate.families import family_of
from substrate.port import resolve_params

CAP = "decision.normalize"


# <brique:capacity name="decision.normalize">
# <brique:section id="#root">
async def decision_normalize(runtime, params):
    values = await resolve_params(params)
    repairs = []
    output = normalize_output(values["pilot"], values["output"], set(values["used_intention_ids"]), repairs)
    return {"output": output, "repairs": repairs}
# </brique:capacity>


SUCCESSION_EXCLUSIVE = ("intentions", "wait_group", "messages", "projection_request")


def _succession_alone(output: Dict[str, Any], repairs: Optional[List[Dict[str, Any]]]) -> Dict[str, Any]:
    """A succession stands alone. A model that writes one next to other fields has decided one of two things, and the code knows which:
    with a summary it decided to succeed, and nothing was executed yet, so the rest is set aside (the successor takes over the message in progress
    and its summary says what remains); without a summary it meant to work, and the succession is set aside."""
    succession = output.get("succession")
    others = [k for k in SUCCESSION_EXCLUSIVE if output.get(k)]
    if succession is None or not others:
        return output
    out = {k: v for k, v in output.items() if k not in SUCCESSION_EXCLUSIVE and k != "succession"}
    summary = succession.get("summary") if isinstance(succession, dict) else None
    if isinstance(summary, (str, dict)) and summary:
        out["succession"] = succession
        if repairs is not None:
            repairs.append({"kind": "succession_alone", "kept": "succession", "dropped": others})
    else:
        for key in others:
            out[key] = output[key]
        if repairs is not None:
            repairs.append({"kind": "succession_alone", "kept": "work", "dropped": ["succession"]})
    return out


def normalize_output(pilot: Dict[str, Any], output: Any, used_ids: Optional[set] = None, repairs: Optional[List[Dict[str, Any]]] = None) -> Any:
    """What is mechanical is the code's, not the model's. Identifiers and families are written here:

    - an intention without an identifier gets one; an identifier already used (in this continuity or earlier in this output) is renamed, and the
      references to it in the wait group follow;
    - the family of an intention is set when the code knows it for certain (a declared or an engine capacity), whatever the model wrote or omitted.
    The decision the journal keeps is the normalized one: the model reads back the identifiers its answers will carry.
    Each repair is appended to `repairs` (when given), so that what the model got wrong can be detected and counted."""
    if not isinstance(output, dict):
        return output
    output = _succession_alone(output, repairs)
    if not isinstance(output.get("intentions"), list):
        group = output.get("wait_group")
        if isinstance(group, dict) and not group.get("expected"):          # no intention, nothing listed: a wait group over nothing is no wait at all
            output = {k: v for k, v in output.items() if k != "wait_group"}
            if repairs is not None:
                repairs.append({"kind": "empty_wait_group_dropped"})
        return output
    out = copy.deepcopy(output)
    taken = set(used_ids or ())
    renamed: Dict[str, str] = {}
    for intention in out["intentions"]:                      # first the identifiers the model wrote: a taken one is renamed
        if isinstance(intention, dict) and isinstance(intention.get("id"), str) and intention["id"].strip():
            original = intention["id"]
            if original in taken:
                suffix = 2
                while f"{original}_{suffix}" in taken:
                    suffix += 1
                intention["id"] = f"{original}_{suffix}"
                renamed.setdefault(original, intention["id"])
                if repairs is not None:
                    repairs.append({"kind": "id_renamed", "from": original, "to": intention["id"]})
            taken.add(intention["id"])
    counter = 0
    for intention in out["intentions"]:                      # then the missing ones, in what is left
        if isinstance(intention, dict) and not (isinstance(intention.get("id"), str) and intention["id"].strip()):
            counter += 1
            while f"i{counter}" in taken:
                counter += 1
            intention["id"] = f"i{counter}"
            taken.add(intention["id"])
    group = out.get("wait_group")
    if isinstance(group, dict) and isinstance(group.get("expected"), list):
        ids = {i.get("id") for i in out["intentions"] if isinstance(i, dict)}
        # A pilot launched with a task answers its launch with its result (/root/agentic/runtime/document/capacity_pilot_launch): waiting for "its continuity" is waiting for
        # that intention. A model that lists the continuity instead would wait for a message that never comes (and for ever if the launch failed).
        launches = {(i.get("parameters") or {}).get("continuity_id"): i for i in out["intentions"]
                    if isinstance(i, dict) and str(i.get("target_capacity", "")).endswith("/pilot.launch") and isinstance(i.get("parameters"), dict) and _launch_waits(i["parameters"])}
        kept = []
        for item in group["expected"]:
            if isinstance(item, dict) and item.get("type") == "continuity" and item.get("ref") in launches:
                launch = launches[item["ref"]]
                if repairs is not None:
                    repairs.append({"kind": "continuity_wait_is_the_launch", "continuity": item["ref"], "intention": launch.get("id")})
                launch["await_response"] = True                   # its answer is what the group waits for; the item itself is dropped (the default covers it)
                continue
            if isinstance(item, dict) and item.get("type", "intention") == "intention":
                ref = renamed.get(item.get("ref"), item.get("ref"))
                if ref not in ids:
                    if repairs is not None:
                        repairs.append({"kind": "expected_dropped", "ref": item.get("ref")})
                    continue                                      # it designates no intention of this output: the model cannot know their identifiers
                item = dict(item, ref=ref)
            kept.append(item)
        group["expected"] = kept                                  # none left for intentions: validation applies the default, every awaited intention
        if not kept and not any(isinstance(i, dict) and i.get("await_response") is True for i in out["intentions"]):
            out.pop("wait_group", None)                           # nothing to wait for (a pilot that only speaks): a wait group over nothing is no wait at all
            if repairs is not None:
                repairs.append({"kind": "empty_wait_group_dropped"})
    known = {c.get("ref"): c.get("target_type") or "user" for c in memory.known_capacities(pilot)}
    for intention in out["intentions"]:
        if isinstance(intention, dict) and isinstance(intention.get("target_capacity"), str):
            certain = family_of(intention["target_capacity"], known)
            if certain:
                written = intention.get("target_type")
                if repairs is not None and written is not None and written != certain:
                    repairs.append({"kind": "family_corrected", "capacity": intention["target_capacity"], "wrote": written, "set": certain})
                intention["target_type"] = certain
        if isinstance(intention, dict) and not intention.get("target_type"):
            intention["target_type"] = "user"                      # a capacity the code does not know is the architect's: user
    return out


def _launch_waits(params: Dict[str, Any]) -> bool:
    """Does a pilot.launch with these parameters wait for the task and answer with its result? (the rule of pilot_launch._waits)"""
    wait = params.get("wait")
    if isinstance(wait, bool):
        return wait and params.get("message") is not None
    return bool(params.get("parent_id")) and params.get("message") is not None
