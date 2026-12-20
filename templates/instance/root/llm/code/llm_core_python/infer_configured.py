# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

from infer_resolve import select
from model_configuration import _problem

# <brique:capacity name="infer.configured">
# <brique:section id="#root">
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
# </brique:capacity>
