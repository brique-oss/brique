from __future__ import annotations

import json
from typing import Any, Dict, List, Optional, Tuple
from . import mcp, memory, remote
from .conversation import conversation
from .kinds import EFFECT_KINDS
from .policy import policy_of
from .schemas import provider_schema, validate_value


# /root/agentic/cognition/request.compose
def _model_of(pilot: Dict[str, Any]) -> Tuple[Optional[str], Optional[str]]:
    model = pilot.get("model")
    if isinstance(model, dict):
        return model.get("provider"), model.get("model")
    if isinstance(model, str) and "/" in model:
        provider, _, name = model.partition("/")
        return provider, name
    return None, model if isinstance(model, str) else None


# Stable (cache-friendly) guidance, kept short: it is paid at every inference and read by weaker models too.
# The provider-facing schema carries the field names and types; this text carries what they mean.
OUTPUT_GUIDE = "\n".join([
    "Reply with one JSON object matching the schema. {unused}At least one field must be used.",
    "- intentions: capacities to invoke (target_capacity, parameters, await_response). await_response true: the Response comes back "
    "to you through a wait_group; false: fire and forget.",
    "- wait_group: only to wait. It waits for all the intentions of this same output with await_response true; list expected only to wait for a "
    "delegated continuity (type continuity, ref = its id). condition: all | any | first_success | n_of_m (with n), over what it waits for.",
    "- messages: to, kind, content (text, or JSON as text). kind user or pilot is recorded in the history; continuity delivers to another continuity (to = its id).",
    "- A message sent with intentions whose Response you await never states their result: you know it only when the Response comes back.",
    "- Free values (parameters, content, intention_update) are JSON written as text, or a plain string.",
    "- projection_request: ask for another view of the history; alone. projection and correlation are JSON text.",
    "- intention_update: your new current intention. succession: continue in a new continuity from your summary; alone.",
])


def schema_style(pilot: Dict[str, Any]) -> str:
    """Provider-facing schema style: Anthropic limits union-typed parameters, so it gets optional properties
    (absent when unused); the other providers get the strict all-required nullable form."""
    provider, _ = _model_of(pilot)
    route = pilot.get("model")
    protocol = route.get("protocol") if isinstance(route, dict) else None
    upstream = (pilot.get("parameters") or {}).get("upstream_provider") or protocol or provider
    return "optional" if upstream == "anthropic" else "nullable"


def output_guide(style: str) -> str:
    unused = "Omit every field you do not use. " if style == "optional" else "Use null for every field you do not use. "
    return OUTPUT_GUIDE.replace("{unused}", unused)


def build_request(pilot: Dict[str, Any], continuity: Dict[str, Any], view: Dict[str, Any], current: Optional[Dict[str, Any]],
                  stimulus: Optional[Dict[str, Any]], correction: Optional[Dict[str, Any]] = None,
                  user_messages: Optional[List[str]] = None, tools: Optional[List[Dict[str, Any]]] = None,
                  tool_choice: Optional[str] = None, mcp_unavailable: Optional[List[Dict[str, Any]]] = None,
                  cognitive: Optional[str] = None, disposition: Optional[str] = None) -> Dict[str, Any]:
    """The request is the conversation, in this order: the stable system text (cognitive frame, pilot_definition, rules, guide, stable
    capacities, initial intention), the journal as messages with their roles, then what is new (the current intention and message, the
    active stimulus, the context pressure). What was sent at the previous inference is the start of what is sent now."""
    provider, model = _model_of(pilot)
    projection = view.get("projection", view)
    frame, history = conversation(projection, skip_kinds=EFFECT_KINDS)      # the cognitive frame opens the system text, once; the decisions say their effects
    # the legacy disposition is the pinned framework then the prompt; an explicit one (prompt_matters) takes the place of both: the framework
    # line is still kept out of the history by conversation(), but not given to the model (prompt_composition)
    system = [disposition] if disposition is not None else frame + [str(pilot.get("prompt", ""))]
    rules = pilot.get("rules") or []
    if rules:
        system.append("Rules:\n" + "\n".join(f"- {r}" for r in rules))
    style = schema_style(pilot)
    system.append(output_guide(style))
    if (mcp.section(pilot) or {}).get("servers"):                             # a pilot with MCP servers: stable, so in the cached prefix
        system.append(mcp.REMOTE_RULE)
    # the stable capacities of the pilot_definition belong to the cached prefix: they grow with the pilot, not with the conversation
    if memory.section(pilot) is not None:                                       # a pilot with memory: stable, so in the cached prefix
        system.append(memory.RULE)
    capacities = [{"ref": c.get("ref"), "target_type": c.get("target_type") or "user", "description": c.get("description")} for c in memory.known_capacities(pilot)]
    if capacities:
        system.append("Available capacities (target_capacity = ref):\n" + json.dumps(capacities, ensure_ascii=False))
    remote_section = remote.section(pilot)
    if remote_section:
        system.append(remote_section)
    allowed, forbidden, allowed_contexts, forbidden_contexts = policy_of(pilot, None)
    if forbidden or forbidden_contexts:
        system.append("Never invoke (refused before any effect): " + ", ".join(forbidden + [f"anything in {c}" for c in forbidden_contexts]))
    if allowed or allowed_contexts:
        system.append("You may invoke only: " + ", ".join(allowed + [f"anything in {c}" for c in allowed_contexts]) + " (and read.capacity / read.meaning to read a contract)")
    system.append("Initial intention:\n" + json.dumps(continuity["initial_intention"], ensure_ascii=False, sort_keys=True))   # immutable: stable
    if cognitive is not None:                          # stable for the whole activation: still in the cached prefix
        system.append(cognitive)
    # the current message is in the history when the projection holds it: the news then only designates it (who and what), never repeats it
    shown_ids = {m.get("id") for m in projection.get("messages") or []}
    designated = {k: current[k] for k in ("id", "kind", "from") if k in current} if current and current.get("id") in shown_ids else current
    news: Dict[str, Any] = {"continuity_id": continuity["id"], "current_intention": continuity["current_intention"], "current_message": designated}
    if stimulus is not None:
        news["active_stimulus"] = {k: v for k, v in stimulus.items() if k != "projection_view"}
    if mcp_unavailable:
        # the MCP servers of the pilot that could not be prepared now, and why: the model is told, so it neither invents a capacity for
        # them nor promises what it cannot do (authentication_required: an operator must log in; nothing the model can do about it)
        news["mcp_unavailable"] = [{"server": u.get("server"), "reason": u.get("reason")} for u in mcp_unavailable]
    if user_messages:                                  # separate from the stimulus, which may be pending at the same time
        block = {"message_ids": list(user_messages)}
        validate_value("user_message", block)
        news["user_message"] = block
    history = [dict(m) for m in history]
    if history:
        history[-1]["cache"] = True                                       # the end of the history: the provider reads the cache up to here next time
    # the system text is stable across inferences: it ends a prefix worth caching
    messages = [{"role": "system", "content": "\n\n".join(system), "cache": True}] + history \
        + [{"role": "user", "content": json.dumps(news, ensure_ascii=False)}]
    if correction is not None:
        messages.append({"role": "user", "content": json.dumps({"validation_error": correction}, ensure_ascii=False)})
    request: Dict[str, Any] = {
        "provider": provider, "model": model, "messages": messages,
        # for whoever observes the request (no provider reads it): who asked, and what the view of the journal was
        "metadata": {"continuity_id": continuity.get("id"), "message_id": (current or {}).get("id"), "current_message": current,
                     "projection_ids": [m.get("id") for m in projection.get("messages") or []], "projection_definition": projection.get("definition")},
        "parameters": pilot.get("parameters") or {},
        "requirements": {"provider": provider, "model": model},
        # a strict-compatible projection of pilot_output: accepted by every provider adapter
        "output": {"format": "json_schema", "schema": remote.output_schema(provider_schema("pilot_output", style=style, describe_depth=0), pilot)},
    }
    model_config = pilot.get("model")
    if isinstance(model_config, dict) and model_config.get("effort"):
        request["requirements"]["reasoning"] = model_config["effort"]
    if tools:                       # the native MCP tools of a pilot that has some, in the gateway's fixed order (a stable cache prefix)
        request["tools"] = tools
        if tool_choice:
            request["tool_choice"] = tool_choice
    return request
