# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

import time

import anthropic_messages
import chat_completions
import openai_responses
from native_tools import uses_native_tools
from provider_sdk import _body, _configuration, _invoke, _normalize, connection_for

# <brique:capacity name="infer.request">
# <brique:section id="#root">
async def infer(runtime, params):
    async with runtime.keepalive():
        provider = params.get("provider")
        request = await params.value("request") or {}
        if not isinstance(request.get("model"), str) or not request["model"].strip():
            raise _configuration("invalid_model_selection", "An explicit model is required for this route")
        if request.get("provider") not in (None, provider):
            raise _configuration("invalid_model_selection", "The request and route providers differ")
        protocol, endpoint, key = await connection_for(runtime, provider)
        output_format = (request.get("output") or {}).get("format") or "text"
        body = (anthropic_messages._adapt_request(request, provider) if protocol == "anthropic"
                else _body(request, provider, protocol == "openai-responses"))
        start = time.monotonic()
        answer = await _invoke(protocol, endpoint, key, body)
        duration = int((time.monotonic() - start) * 1000)
        if protocol == "anthropic":
            response = anthropic_messages._normalize_response(answer, duration, output_format, uses_native_tools(request))
        elif uses_native_tools(request):
            response = _normalize(answer, duration, output_format, provider, protocol == "openai-responses")
        elif protocol == "openai-responses":
            response = openai_responses._normalize_response(answer, duration, output_format)
        else:
            response = chat_completions._normalize_response(answer, duration, output_format, provider)
        if protocol != "anthropic":
            usage = answer.get("usage") or {}
            details = usage.get("input_tokens_details") or usage.get("prompt_tokens_details") or {}
            if details.get("cached_tokens"):
                response["usage"]["cached_input_tokens"] = details["cached_tokens"]
            created = details.get("cache_creation_tokens") or details.get("cache_write_tokens")
            if created:
                response["usage"]["cache_creation_input_tokens"] = created
        response["resolved"]["provider"] = provider
        for block in response["output"].get("assistant_content", []):
            if block["type"] == "provider_block":
                block["provider"] = provider
        return {"response": response}
# </brique:capacity>
