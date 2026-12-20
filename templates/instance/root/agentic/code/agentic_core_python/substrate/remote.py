"""The remote instances of a pilot (/root/agentic/pilot/document/remote_instances).

A pilot_definition names other Brique instances in remote_instances, each by its external address (@ext_<principal>[~<machine>]). An intention
says which instance it addresses with its field instance (local by default) and keeps its target /root/...: the dispatch reference is then
@ext_...:/root/... The receiving instance decides; agentic checks only that the instance is declared.

vocabulary.query and meaning.query without instance are discovery: every instance is asked at once, each remote one waited for at most
limits.remote_discovery_timeout_s; the vocabularies are merged into one, the meaning rows tagged with their instance, and the answer says which
instances are connected. Pure functions here, the calls are made by the caller (ask_all receives the function that calls).
"""
from __future__ import annotations

import asyncio
import json
import re
from typing import Any, Awaitable, Callable, Dict, List, Optional, Tuple

LOCAL = "local"
VOCABULARY_QUERY = "/root/vocabulary.query"
MEANING_QUERY = "/root/meaning.query"
DISCOVERY = (VOCABULARY_QUERY, MEANING_QUERY)
DEFAULT_TIMEOUT_S, MIN_TIMEOUT_S, MAX_TIMEOUT_S = 5.0, 1.0, 60.0
_ADDRESS = re.compile(r"@ext_[A-Za-z0-9_.-]+(~[A-Za-z0-9_.-]+)?")


def valid_address(value: Any) -> bool:
    return isinstance(value, str) and _ADDRESS.fullmatch(value) is not None


def declared(pilot: Optional[Dict[str, Any]]) -> List[Dict[str, Any]]:
    """The remote instances of a pilot_definition with a valid address, once each, in the declared order."""
    seen, out = set(), []
    entries = (pilot or {}).get("remote_instances") if isinstance(pilot, dict) else None
    for entry in entries if isinstance(entries, list) else []:
        address = entry.get("address") if isinstance(entry, dict) else None
        if valid_address(address) and address not in seen:
            seen.add(address)
            description = entry.get("description")
            out.append({"address": address, "description": description if isinstance(description, str) else ""})
    return out


def addresses(pilot: Optional[Dict[str, Any]]) -> List[str]:
    return [entry["address"] for entry in declared(pilot)]


def timeout_of(pilot: Optional[Dict[str, Any]]) -> float:
    limits = (pilot or {}).get("limits") if isinstance(pilot, dict) else None
    value = limits.get("remote_discovery_timeout_s") if isinstance(limits, dict) else None
    if isinstance(value, bool) or not isinstance(value, (int, float)):
        return DEFAULT_TIMEOUT_S
    return float(min(max(value, MIN_TIMEOUT_S), MAX_TIMEOUT_S))


def instance_of(intention: Dict[str, Any]) -> str:
    value = intention.get("instance")
    return value if isinstance(value, str) and value else LOCAL


def is_remote(instance: str) -> bool:
    return instance != LOCAL


def dispatch_ref(target: str, instance: str) -> str:
    """The reference an intention is sent to: its target on the local instance, @ext_...:<target> on another."""
    return target if not is_remote(instance) else f"{instance}:{target}"


def discovery_instances(intention: Dict[str, Any], remote: List[str]) -> Optional[List[str]]:
    """The instances a discovery intention asks (every one without instance, the one it names otherwise), or None when it is not a discovery
    over instances: not vocabulary.query or meaning.query, or a pilot without remote instances (everything stays as before)."""
    if not remote or intention.get("target_capacity") not in DISCOVERY:
        return None
    named = intention.get("instance")
    return [LOCAL] + remote if not named else [named]


def instance_error(intention: Dict[str, Any], remote: List[str]) -> Optional[str]:
    """Why the instance of an intention is not acceptable, or None."""
    if "instance" not in intention or intention.get("instance") is None:
        return None
    value = intention["instance"]
    if value == LOCAL:
        return None
    if not isinstance(value, str) or not value:
        return "instance must be local or the address of a remote instance of the pilot_definition"
    if value not in remote:
        return f"instance {value!r} is neither local nor a remote instance of the pilot_definition ({', '.join([LOCAL] + remote)})"
    return None


def intention_item(schema: Dict[str, Any]) -> Optional[Dict[str, Any]]:
    """The object schema of one intention in the structured output (optional style: the array itself; nullable style: inside its anyOf)."""
    try:
        node = schema["properties"]["intentions"]
        return node["items"] if "items" in node else node["anyOf"][0]["items"]
    except (KeyError, IndexError, TypeError):
        return None


def output_schema(schema: Dict[str, Any], pilot: Optional[Dict[str, Any]]) -> Dict[str, Any]:
    """The structured output asked of the model: the field instance of an intention only for a pilot that declares remote instances, so that a
    pilot without them gets exactly the request it got before."""
    if declared(pilot):
        return schema
    item = intention_item(schema)
    if item is not None and "instance" in item.get("properties", {}):
        item["properties"].pop("instance")
        if "instance" in item.get("required", []):
            item["required"] = [k for k in item["required"] if k != "instance"]
    return schema


# ------------------------------------------------------------------ discovery
Answer = Tuple[str, Optional[Dict[str, Any]], Optional[str]]          # (instance, payload when it answered, reason when it did not)


async def ask_all(call: Callable[[str, Optional[float]], Awaitable[Dict[str, Any]]], target: str, instances: List[str], timeout_s: float) -> List[Answer]:
    """Ask these instances at once (local and every remote one for a discovery without instance, the one named otherwise); call(ref, timeout)
    returns a canonical Response. A remote instance that does not answer within timeout_s is not connected (timeout); the local one keeps the
    ordinary budget of a call."""
    async def one(instance: str) -> Answer:
        ref = dispatch_ref(target, instance)
        try:
            if is_remote(instance):
                response = await asyncio.wait_for(call(ref, timeout_s), timeout_s + 1.0)     # the library budget first, this bound in any case
            else:
                response = await call(ref, None)
        except asyncio.TimeoutError:
            return instance, None, "timeout"
        except Exception as exc:                                   # noqa: BLE001 - an instance that fails is information, never the failure of the query
            return instance, None, getattr(exc, "code", None) or "unavailable"
        if not isinstance(response, dict):
            return instance, None, "unavailable"
        if response.get("status") == "ok":
            payload = response.get("payload")
            return instance, payload if isinstance(payload, dict) else {}, None
        error = response.get("error") if isinstance(response.get("error"), dict) else {}
        code = error.get("code") or "unavailable"
        if target == VOCABULARY_QUERY and code == "not_found":
            return instance, {"vocabulary": {}}, None              # the branch does not exist there: an empty vocabulary, not a failure
        return instance, None, str(code)
    return list(await asyncio.gather(*(one(instance) for instance in instances)))


def _sort_key(value: Any) -> str:
    return value if isinstance(value, str) else json.dumps(value, sort_keys=True, ensure_ascii=False)


def merge_vocabulary(vocabularies: List[Any]) -> Dict[str, Any]:
    """One vocabulary: the same nested paths, under each path the union of the values, sorted, without duplicates."""
    def merge(a: Any, b: Any) -> Any:
        if isinstance(a, dict) and isinstance(b, dict):
            out = dict(a)
            for key, value in b.items():
                out[key] = merge(out[key], value) if key in out else value
            return out
        values = (a if isinstance(a, list) else [a]) + (b if isinstance(b, list) else [b])
        unique = {_sort_key(v): v for v in values}
        return [unique[k] for k in sorted(unique)]

    def normalize(value: Any) -> Any:                             # one vocabulary alone gets the same order a merge gives
        if isinstance(value, dict):
            return {k: normalize(v) for k, v in value.items()}
        if isinstance(value, list):
            unique = {_sort_key(v): v for v in value}
            return [unique[k] for k in sorted(unique)]
        return value

    merged: Dict[str, Any] = {}
    for vocabulary in vocabularies:
        if isinstance(vocabulary, dict):
            merged = merge(merged, vocabulary)
    return normalize(merged)


def connection(answers: List[Answer]) -> Tuple[List[str], Dict[str, str]]:
    connected = [instance for instance, payload, _ in answers if payload is not None]
    not_connected = {instance: reason for instance, payload, reason in answers if payload is None}
    return connected, not_connected


def discovery_response(target: str, params: Dict[str, Any], answers: List[Answer]) -> Dict[str, Any]:
    """The one canonical Response the pilot receives for a discovery over every instance."""
    connected, not_connected = connection(answers)
    if not connected:
        return {"status": "error", "error": {"origin": "agentic", "code": "unavailable", "message": "no instance answered the discovery",
                                             "details": {"not_connected": not_connected}}}
    answered = [(instance, payload) for instance, payload, _ in answers if payload is not None]
    if target == VOCABULARY_QUERY:
        payload: Dict[str, Any] = {"axis": params.get("axis"), "path": params.get("path"),
                                   "vocabulary": merge_vocabulary([p.get("vocabulary") for _, p in answered])}
    else:
        rows = [dict(row, instance=instance) for instance, p in answered for row in (p.get("result") or []) if isinstance(row, dict)]
        payload = {"result": rows}
        truncated = [instance for instance, p in answered if p.get("truncated")]
        if truncated:
            payload["truncated"] = truncated
    payload.update(connected=connected, not_connected=not_connected)
    return {"status": "ok", "payload": payload}


def section(pilot: Optional[Dict[str, Any]]) -> Optional[str]:
    """The stable part of the system text that names the remote instances, or None without any."""
    entries = declared(pilot)
    if not entries:
        return None
    lines = ["## Remote instances",
             "Besides the instance where you run (local), you may reach these instances:"]
    lines += [f"- {e['address']}" + (f": {e['description']}" if e["description"] else "") for e in entries]
    lines += ["An intention addresses the local instance unless it says otherwise with its field instance (local or one of these addresses); "
              "its target_capacity stays /root/... on that instance, never an @ext_ address.",
              "vocabulary.query and meaning.query without instance ask every instance: the vocabulary comes back merged, every meaning.query row "
              "carries its instance, and the answer lists connected and not_connected instances. To use what a row names, address its ctx_id "
              "with its instance.",
              "The instance that receives an intention decides it: what it refuses answers unauthorized or not_found, and an empty answer from "
              "another instance proves nothing."]
    return "\n".join(lines)
