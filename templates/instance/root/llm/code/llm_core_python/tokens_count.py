from __future__ import annotations

import asyncio

import httpx

from retry import post_with_retry

ANTHROPIC_VERSION = "2023-06-01"
COUNT_TIMEOUT_S = 60        # the whole count, attempts included, as in Rust


def _provider_of(request, provided):
    """The provider counted: the request's own, or the capacity's parameter when the request names none (absent or null, as in
    Rust); both must agree when both are given."""
    provider = request.get("provider")
    if provider is None:
        provider = provided
    if not isinstance(provider, str) or not provider.strip():
        raise ValueError("tokens.count requires a provider")
    if provided is not None and provided != provider:
        raise ValueError("The request and counting providers differ")
    return provider


def _input_tokens(answer):
    """The count the provider answered: its input_tokens (0 when absent). An answer that is not a JSON object, or whose count is
    not a number, is an error: a count of 0 would hide it."""
    if not isinstance(answer, dict):
        raise ValueError("The provider answered the count with no JSON object")
    count = answer.get("input_tokens", 0)
    if isinstance(count, bool) or not isinstance(count, (int, float)):
        raise ValueError("The provider answered the count with no number of input tokens")
    return int(count)


def _body_of(provider_request: dict) -> dict:
    """The counting endpoint takes what is read as input; the generation limits are not part of it."""
    return {k: v for k, v in provider_request.items() if k in ("model", "messages", "system", "output_config", "tools", "tool_choice")}


# <brique:capacity name="tokens.count">
# <brique:section id="#root">
async def tokens_count(runtime, params: dict) -> dict:
    from anthropic_messages import _adapt_request    # the same adaptation as the inference: what is counted is what would be sent
    from provider_sdk import _provider_error, _provider_message_from_body, connection_for, failure_error
    request = dict(await params.value("request") or {})
    provider = _provider_of(request, params.get("provider"))
    protocol, endpoint, api_key = await connection_for(runtime, provider)
    if protocol != "anthropic":
        raise ValueError(f"tokens.count does not count for provider '{provider}'")
    request.setdefault("parameters", {}).setdefault("max_output_tokens", 1)     # required by the adaptation, unused by the count
    body = _body_of(_adapt_request(request, provider))
    headers = {"anthropic-version": ANTHROPIC_VERSION, "Content-Type": "application/json"}
    if api_key:
        headers["x-api-key"] = api_key
    async def count():
        # trust_env: a proxy and a certificate bundle given to this wrapper (run.inherit_env) are followed (X4-14).
        async with httpx.AsyncClient(timeout=COUNT_TIMEOUT_S, trust_env=True) as client:
            return await post_with_retry(client, endpoint.rstrip("/") + "/messages/count_tokens", headers=headers, json=body)
    try:
        resp = await asyncio.wait_for(count(), COUNT_TIMEOUT_S)
    except (httpx.TransportError, asyncio.TimeoutError) as exc:
        raise failure_error(exc, [api_key or ""]) from None
    if not resp.is_success:
        raise _provider_error(resp.status_code, _provider_message_from_body(resp.text, [api_key or ""]))
    return {"input_tokens": _input_tokens(resp.json())}
# </brique:capacity>
