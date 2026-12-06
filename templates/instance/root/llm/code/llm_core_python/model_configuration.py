# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

import asyncio
import json
import re
from types import MappingProxyType

from wrapper.errors import CapacityCallError
from wrapper.matter_client import MatterClient


LEVELS = ("fast", "standard", "deep")
PROVIDER_ID = re.compile(r"[a-z0-9][a-z0-9_.-]{0,63}")


def _problem(message, reason="model_configuration", **details):
    return CapacityCallError("configuration", message, {"reason": reason, **details})


def _text(value):
    return isinstance(value, str) and bool(value) and value == value.strip()


def validate(value, revision):
    if value == {}:
        raise _problem("Configure a provider and a default model in Models", "model_configuration_missing")
    if not isinstance(value, dict) or set(value) - {"default_provider", "default_level", "providers"}:
        raise _problem("Invalid model configuration")
    provider = value.get("default_provider")
    level = value.get("default_level", "fast")
    providers = value.get("providers")
    if not _text(provider) or level not in LEVELS or not isinstance(providers, dict):
        raise _problem("Invalid default provider, level or providers map")
    levels = {}
    connections = {}
    for name, entry in providers.items():
        if (not PROVIDER_ID.fullmatch(name) or name in ("fake", "recorded") or not isinstance(entry, dict)
                or set(entry) - {"levels", "connection"}):
            raise _problem("Invalid configured provider", provider=name)
        connection = entry.get("connection")
        if connection is not None:
            from provider_sdk import validate_connection
            connections[name] = validate_connection(connection)
        mappings = entry.get("levels", {})
        if not isinstance(mappings, dict) or (connection is None and not mappings):
            raise _problem("Provider must configure at least one level", provider=name)
        for key, route in mappings.items():
            if (key not in LEVELS or not isinstance(route, dict) or set(route) - {"model", "effort"}
                    or not _text(route.get("model")) or ("effort" in route and not _text(route["effort"]))):
                raise _problem("Invalid model level mapping", provider=name, level=key)
            levels[(name, key)] = MappingProxyType({"provider": name, "model": route["model"],
                                                    **({"effort": route["effort"]} if "effort" in route else {})})
    if (provider, level) not in levels:
        raise _problem("Default provider has no mapping for the default level", provider=provider, level=level)
    return provider, level, MappingProxyType(levels), revision, MappingProxyType(connections)


async def load_configuration(runtime):
    try:
        # Startup has wrapper authority and no parent Capacity invocation.
        # Responses go back to the wrapper bound to the origin Capacity.
        for capacity in ("infer.resolve", "infer.request", "infer.configured", "tokens.count"):
            descriptor = runtime.ctx_dir / "capacity" / (capacity + ".json")
            try:
                binding = json.loads(descriptor.read_text(encoding="utf-8"))["brique"]
            except (OSError, ValueError, KeyError):
                continue
            if binding.get("wrapper") == runtime.wrapper_name:
                break
        else:
            raise _problem("No inference Capacity is bound to this wrapper")
        view = await MatterClient(runtime, runtime.ctx_id, from_cap=capacity, timeout_s=5).read("model_configuration")
        if view.revision <= 0:
            raise _problem("Cannot read a committed model configuration")
        return validate(view.content, view.revision), None
    except CapacityCallError as exc:
        return None, exc if exc.code == "configuration" else _problem("Cannot read model_configuration", cause=exc.reason or exc.code)
    except (asyncio.TimeoutError, OSError, TypeError, ValueError, KeyError) as exc:
        return None, _problem(f"Cannot load model_configuration: {type(exc).__name__}")


async def select(runtime, params):
    async with runtime.scheduler.yielding():
        configuration, problem = await asyncio.shield(runtime.model_configuration)
    if problem is not None:
        raise CapacityCallError(problem.code, str(problem), problem.details)
    default_provider, default_level, levels, revision, connections = configuration
    provider = params.get("provider")
    level = params.get("level")
    if provider is not None and (not _text(provider) or level is None):
        raise _problem("A configured provider selection requires an explicit level", "invalid_model_selection")
    provider = default_provider if provider is None else provider
    level = default_level if level is None else level
    if not _text(level) or level not in LEVELS:
        raise _problem("Unsupported inference level", "invalid_model_selection", provider=provider)
    route = levels.get((provider, level))
    if route is None:
        raise _problem("Provider has no mapping for the requested level", "model_level_unavailable", provider=provider, level=level)
    result = {**route, "level": level, "configuration_revision": revision}
    if provider in connections:
        result["protocol"] = connections[provider]["protocol"]
    return result


async def infer_configured(runtime, params):
    request = await params.value("request")
    if not isinstance(request, dict):
        raise _problem("request must be an object", "invalid_model_selection")
    constraints = request.get("requirements", {})
    if not isinstance(constraints, dict):
        raise _problem("request requirements must be an object", "invalid_model_selection")
    if request.get("model") is not None or constraints.get("model") is not None:
        raise _problem("An explicit model requires the direct provider selection", "invalid_model_selection")
    route = await select(runtime, params)
    provider, model = route["provider"], route["model"]
    for constraint in (request.get("provider"), constraints.get("provider")):
        if constraint is not None and constraint != provider:
            raise _problem("Requested provider conflicts with the configured provider", "invalid_model_selection", provider=provider)
    requirements = {**constraints, "provider": provider, "model": model}
    requirements.pop("reasoning", None)
    if "effort" in route:
        requirements["reasoning"] = route["effort"]
    request = {**request, "provider": provider, "model": model, "requirements": requirements}
    async with runtime.keepalive():
        result = await runtime.calls.call(to_context=runtime.ctx_id, to_cap="infer",
                                          params={"provider": provider, "request": request})
        return {"response": await result.value("response")}
