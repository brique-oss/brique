# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

import asyncio

from wrapper.errors import CapacityCallError
from model_configuration import LEVELS, _problem, _text

# <brique:capacity name="infer.resolve">
# <brique:section id="#root">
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
# </brique:capacity>
