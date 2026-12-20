# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

import asyncio
import hashlib
import ipaddress
import json
import os
import time
from importlib.metadata import version
from urllib.parse import urlsplit

import httpx

from wrapper.errors import CapacityCallError
import anthropic_messages
import chat_completions
import openai_responses
from native_tools import check_tool_pairing, uses_native_tools, validate_tools
from retry import ATTEMPTS, RETRIABLE_STATUS, delay_s

# Compatibility for the Python 3.9-compatible LiteLLM pin, which predates sampling metadata.
# https://platform.claude.com/docs/en/build-with-claude/extended-thinking
_ANTHROPIC_DEFAULT_SAMPLING = {
    "claude-haiku-5-5",
    "claude-sonnet-5", "claude-sonnet-5-5",
    "claude-opus-4-7", "claude-opus-4-8", "claude-opus-5", "claude-opus-5-5",
    "claude-fable-5", "claude-fable-5-1", "claude-fable-5-2",
    "claude-mythos-preview", "claude-mythos-5", "claude-mythos-5-1", "claude-mythos-5-2",
}


def _configuration(reason, message):
    return CapacityCallError("configuration", message, {"reason": reason})


def validate_connection(value):
    error = _configuration("invalid_connection", "Invalid model connection")
    if not isinstance(value, dict) or set(value) != {"protocol", "base_url", "authentication"}:
        raise error
    address = value["base_url"]
    if (value["protocol"] not in ("anthropic", "openai-responses", "openai-chat")
            or value["authentication"] not in ("none", "api_key") or not isinstance(address, str)
            or len(address.encode()) > 1024 or any(c in address for c in "?#\\ \t\r\n")):
        raise error
    try:
        parsed = urlsplit(address)
        if (parsed.scheme not in ("http", "https") or not parsed.hostname
                or parsed.username is not None or parsed.password is not None):
            raise error
        if parsed.scheme == "http" and value["authentication"] == "api_key" and not ipaddress.ip_address(parsed.hostname).is_loopback:
            raise error
    except ValueError:
        raise error from None
    return dict(value)


async def connection_for(runtime, provider):
    async with runtime.scheduler.yielding():
        configuration, problem = await asyncio.shield(runtime.model_configuration)
    if problem is not None:
        raise CapacityCallError(problem.code, str(problem), problem.details)
    connection = configuration[4].get(provider)
    if connection is None:
        raise CapacityCallError("configuration", "Configure the provider connection in model_configuration",
                                {"reason": "missing_connection", "provider": provider})
    protocol, endpoint = connection["protocol"], connection["base_url"]
    if connection["authentication"] == "none":
        return protocol, endpoint, None
    digest = hashlib.sha256(f"{provider}\n{protocol}\n{endpoint}".encode()).hexdigest()[:48]
    key = json.loads(os.environ.get("BRIQUE_WRAPPER_SECRETS", "{}")).get("llm-" + digest)
    if not key:
        raise _configuration("missing_authentication", "No API key is active for this provider connection")
    return protocol, endpoint, key


def _body(request, provider, responses):
    native = uses_native_tools(request)
    plain = {**request, "tools": [], "messages": []} if native else request
    body = openai_responses._options_body(plain) if responses else chat_completions._options_body(plain)
    if not native:
        return body
    messages = request.get("messages") or []
    check_tool_pairing(messages)
    history = []
    for message in messages:
        role, content = message["role"], message["content"]
        if not isinstance(content, list):
            history.append({"role": role, "content": content})
            continue
        text, calls, reasoning = [], [], None
        for block in content:
            kind = block.get("type")
            if kind == "text":
                text.append(block["text"])
            elif kind == "tool_call":
                arguments = json.dumps(block["arguments"], ensure_ascii=False, separators=(",", ":"))
                if responses:
                    history.append({"type": "function_call", "call_id": block["id"], "name": block["name"], "arguments": arguments})
                else:
                    calls.append({"id": block["id"], "type": "function", "function": {"name": block["name"], "arguments": arguments}})
            elif kind == "tool_result":
                result = block.get("content")
                if not isinstance(result, str):
                    result = json.dumps(result, ensure_ascii=False, separators=(",", ":"))
                if responses:
                    history.append({"type": "function_call_output", "call_id": block["call_id"], "output": result})
                else:
                    history.append({"role": "tool", "tool_call_id": block["call_id"], "content": result})
            elif kind == "provider_block" and block.get("provider") == provider and responses:
                history.append(block["block"])
            elif (kind == "provider_block" and block.get("provider") == provider
                  and block["block"].get("type") == "reasoning_content"):
                reasoning = block["block"]["text"]
            else:
                raise ValueError("Unsupported message block for the selected provider")
        if text or calls or reasoning is not None:
            item = {"role": role, "content": "".join(text)}
            if calls:
                item["tool_calls"] = calls
            if reasoning is not None:
                item["reasoning_content"] = reasoning
            history.append(item)
    body["input" if responses else "messages"] = history
    tools = request.get("tools", [])
    validate_tools(tools)
    if tools:
        functions = [{"name": t["name"], "description": t.get("description") or "",
                      "parameters": t["input_schema"]} for t in tools]
        body["tools"] = [{"type": "function", **function} if responses else {"type": "function", "function": function}
                         for function in functions]
    choice = request.get("tool_choice")
    if choice is not None:
        if choice not in ("auto", "none"):
            raise ValueError("Unsupported tool_choice")
        body["tool_choice"] = choice
    return body


def _normalize(raw, duration, output_format, provider, responses):
    assistant, calls = [], []

    def tool(call_id, name, arguments):
        call = {"id": call_id, "name": name, "arguments": json.loads(arguments)}
        calls.append(call)
        assistant.append({"type": "tool_call", **call})

    if responses:
        for item in raw.get("output") or []:
            if item.get("type") == "function_call":
                tool(item["call_id"], item["name"], item["arguments"])
            elif item.get("type") == "reasoning":
                assistant.append({"type": "provider_block", "provider": provider, "block": item})
            elif item.get("type") == "message":
                assistant.extend({"type": "text", "text": part["text"]} for part in item.get("content", [])
                                 if part.get("type") == "output_text")
    else:
        message = (raw.get("choices") or [{}])[0].get("message") or {}
        if message.get("reasoning_content") is not None:
            assistant.append({"type": "provider_block", "provider": provider,
                              "block": {"type": "reasoning_content", "text": message["reasoning_content"]}})
        if isinstance(message.get("content"), str) and message["content"]:
            assistant.append({"type": "text", "text": message["content"]})
        for item in message.get("tool_calls") or []:
            tool(item["id"], item["function"]["name"], item["function"]["arguments"])
    read_format = "text" if calls else output_format
    response = (openai_responses._normalize_response(raw, duration, read_format) if responses
                else chat_completions._normalize_response(raw, duration, read_format, provider))
    if calls:
        if response["finish_reason"] in ("length", "max_output_tokens"):
            raise ValueError("The model reached its token limit inside a tool call")
        response["output"] = {"format": output_format, "content": None, "tool_calls": calls, "assistant_content": assistant}
    elif assistant:
        response["output"]["assistant_content"] = assistant
    return response


def _provider_error(status, provider_message=None):
    """The refusal of the provider, with an extract of its own message (decision C of review K-05)."""
    if status in (401, 403):
        reason, message = "authentication_refused", "The provider refused access with this API key"
    elif status == 404:
        reason, message = "model_unavailable", "The provider could not find this model or endpoint"
    elif status == 429:
        reason, message = "rate_limit", "The provider reported a rate or quota limit"
    elif status:
        reason, message = "provider_refused", "The provider refused the inference request"
    else:
        reason, message = "provider_unreachable", "The provider did not return a usable response"
    details = {"reason": reason, **({"status": status} if status else {})}
    if provider_message:
        details["provider_message"] = provider_message
    return CapacityCallError("inference", message, details)


PROVIDER_MESSAGE_MAX = 300       # at most this many characters of the provider's own message are passed on


def failure_status(exc):
    """The HTTP status of a failed call, None when the provider was not reached: a connection that failed, a timeout, or a
    URL the transport refused. Classified by the type of the failure, not by the status an SDK gives it (LiteLLM says 500 for a
    connection error, 408 for a timeout): a provider that was not reached did not refuse anything (provider_unreachable, as in
    Rust)."""
    return None if unreached(exc) else getattr(exc, "status_code", None)


def unreached(exc):
    """Whether the provider was not reached: a broken connection, a timeout, or a URL the transport refused. Such a failure
    is asked again like a transient status; any other failure without a status is not."""
    types = (httpx.RequestError, asyncio.TimeoutError)
    try:
        import openai
        types += (openai.APIConnectionError,)       # LiteLLM's APIConnectionError and Timeout derive from it
    except ImportError:
        pass
    seen = set()
    while exc is not None and id(exc) not in seen:  # LiteLLM may wrap a ConnectError in an exception of status 500
        if isinstance(exc, types):
            return True
        seen.add(id(exc))
        exc = exc.__cause__ or exc.__context__
    return False


def failure_error(exc, secrets):
    """The typed error of a failed call (failure_status), with the provider's own message when it answered."""
    status = failure_status(exc)
    return _provider_error(status, _provider_message_of(exc, secrets) if status else None)


def _provider_message_of(exc, secrets):
    """The message a provider gave with a refusal: `error.message` of its body (the SDK's parsed body, or the text of the
    HTTP response), `error` when it is text, `message`, else the text of the exception; then cleaned. Same rule as Rust."""
    body = getattr(exc, "body", None)
    if not isinstance(body, (dict, str)):
        response = getattr(exc, "response", None)
        try:
            body = response.text if response is not None else None
        except Exception:
            body = None
    return (_provider_message_from_body(body, secrets)
            or _provider_message_from_body(str(getattr(exc, "message", None) or exc), secrets))


def _provider_message_from_body(body, secrets):
    """The provider's message in the body of a refusal (a parsed dict or its text), cleaned; None when the body says nothing."""
    text, raw = None, body if isinstance(body, str) else None
    if isinstance(body, str):
        try:
            parsed = json.loads(body)
        except ValueError:
            parsed = None
        body, text = (parsed, None) if isinstance(parsed, dict) else (None, body)
    if isinstance(body, dict):
        error = body.get("error")
        if isinstance(error, dict) and isinstance(error.get("message"), str):
            text = error["message"]
        elif isinstance(error, str):
            text = error
        elif isinstance(body.get("message"), str):
            text = body["message"]
        else:
            text = raw if raw is not None else json.dumps(body)      # the body as the provider wrote it, like the Rust core
    if text is None:
        return None
    return _clean_provider_message(str(text), secrets) or None


def _clean_provider_message(text, secrets):
    """Never pass a secret on: each given secret (8 characters or more) is replaced, the word after "Bearer" is masked, and
    so is any word holding 32 or more key-like characters in a row (letters, digits, '-', '_'). Whitespace is collapsed and
    the result cut at PROVIDER_MESSAGE_MAX characters. The same rule as the Rust core."""
    for secret in secrets:
        if secret and len(secret) >= 8:
            text = text.replace(secret, "[redacted]")
    words, after_bearer = [], False
    for word in text.split():
        run = longest = 0
        for c in word:
            if (c.isascii() and c.isalnum()) or c in "-_":
                run += 1
                longest = max(longest, run)
            else:
                run = 0
        words.append("[redacted]" if after_bearer or longest >= 32 else word)
        after_bearer = word.lower() == "bearer"
    return " ".join(words)[:PROVIDER_MESSAGE_MAX]


async def _invoke(protocol, endpoint, key, body):
    os.environ["LITELLM_LOCAL_MODEL_COST_MAP"] = "True"
    import litellm
    import openai
    from litellm.anthropic_interface.messages import acreate
    from litellm.llms.custom_httpx.http_handler import AsyncHTTPHandler

    litellm.telemetry = False
    endpoint = endpoint.rstrip("/")
    suffix = {"anthropic": "/messages", "openai-responses": "/responses", "openai-chat": "/chat/completions"}[protocol]
    target = httpx.URL(endpoint + suffix)

    async def authorize(request):
        # Older LiteLLM versions append their default Anthropic path even when
        # a custom full Messages endpoint was supplied. Normalize only that
        # exact derived URL, before applying the credential destination check.
        if protocol == "anthropic" and request.url == httpx.URL(str(target) + "/v1/messages"):
            request.url = target
        if request.method != "POST" or request.url != target:
            raise httpx.RequestError("Request outside the approved model endpoint", request=request)
        request.headers.pop("Authorization", None)
        request.headers.pop("x-api-key", None)
        if key and protocol == "anthropic":
            request.headers["x-api-key"] = key
        elif key:
            request.headers["Authorization"] = "Bearer " + key

    sdk_key = "brique-transport"
    model = body["model"]
    if protocol == "anthropic" and ("temperature" in body or "top_p" in body):
        catalog_entry = litellm.model_cost.get("anthropic/" + model) or litellm.model_cost.get(model, {})
        fixed_sampling = catalog_entry.get("supports_sampling_params") is False
        if version("litellm") == "1.83.9" and model in _ANTHROPIC_DEFAULT_SAMPLING:
            fixed_sampling = True
        supported = (() if fixed_sampling else litellm.get_supported_openai_params(
            model=model, custom_llm_provider="anthropic"))
        if supported is not None:
            body = {name: value for name, value in body.items()
                    if name not in ("temperature", "top_p") or name in supported}
    elif protocol == "openai-responses":
        body = {**body, "store": False}
        if body.get("reasoning") or body.get("tools") or litellm.supports_reasoning(model=model, custom_llm_provider="openai"):
            body["include"] = ["reasoning.encrypted_content"]
        if (("temperature" in body or "top_p" in body)
                and litellm.openaiOSeriesConfig.is_model_o_series_model(model=model)):
            body.pop("temperature", None)
            body.pop("top_p", None)
    headers = {"request": [authorize]}
    async def execute():
        for attempt in range(ATTEMPTS):
            try:
                return await _sdk_call(protocol, endpoint, sdk_key, body, model, headers,
                                       litellm, openai, acreate, AsyncHTTPHandler)
            except Exception as exc:
                status = failure_status(exc)
                if attempt + 1 == ATTEMPTS or not (status in RETRIABLE_STATUS or unreached(exc)):
                    raise failure_error(exc, [key or ""]) from None
                response = getattr(exc, "response", None)
                retry_after = response.headers.get("retry-after") if response is not None else None
                await asyncio.sleep(max(0, delay_s(attempt, retry_after)))

    try:
        return await asyncio.wait_for(execute(), 120)
    except asyncio.TimeoutError:
        raise _provider_error(None) from None


async def _sdk_call(protocol, endpoint, key, body, model, hooks, litellm, openai, acreate, handler_type):
    if protocol in ("anthropic", "openai-responses"):
        handler = handler_type(timeout=120, event_hooks=hooks)
        try:
            if protocol == "anthropic":
                answer = await acreate(**{**body, "model": "anthropic/" + model}, api_base=endpoint + "/messages", api_key=key,
                                       client=handler, timeout=120)
            else:
                answer = await litellm.aresponses(**{**body, "model": "openai/" + model}, api_base=endpoint, api_key=key,
                                                 client=handler, timeout=120, num_retries=0, drop_params=True)
        finally:
            await handler.client.aclose()
    else:
        # trust_env: a proxy and a certificate bundle given to this wrapper (run.inherit_env) are followed, as by LiteLLM's
        # handler and by the Rust core (X4-14).
        async with httpx.AsyncClient(timeout=120, trust_env=True, event_hooks=hooks) as transport:
            chat = openai.AsyncOpenAI(base_url=endpoint, api_key=key, http_client=transport, max_retries=0)
            # Use the SDK's Chat Completions operation explicitly. LiteLLM's
            # completion router can switch a recognized model to Responses.
            answer = await chat.chat.completions.create(**body)
    return answer if isinstance(answer, dict) else answer.model_dump()
