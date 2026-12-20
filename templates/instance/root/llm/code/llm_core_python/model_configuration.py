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


def start_configuration(runtime):
    """Keep the one configuration snapshot acquired at wrapper startup."""
    runtime.model_configuration = asyncio.create_task(load_configuration(runtime))
    return runtime.model_configuration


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
