from __future__ import annotations

import httpx

from retry import post_with_retry

ANTHROPIC_VERSION = "2023-06-01"


def _body_of(provider_request: dict) -> dict:
    """The counting endpoint takes what is read as input; the generation limits are not part of it."""
    return {k: v for k, v in provider_request.items() if k in ("model", "messages", "system", "output_config", "tools", "tool_choice")}


# <brique:capacity name="tokens.count">
async def tokens_count(runtime, params: dict) -> dict:
    from anthropic_messages import _adapt_request    # the same adaptation as the inference: what is counted is what would be sent
    from provider_sdk import connection_for
    request = dict(await params.value("request") or {})
    provided = params.get("provider")
    provider = request.get("provider", provided)
    if not isinstance(provider, str) or not provider.strip():
        raise ValueError("tokens.count requires a provider")
    if provided is not None and provided != provider:
        raise ValueError("The request and counting providers differ")
    protocol, endpoint, api_key = await connection_for(runtime, provider)
    if protocol != "anthropic":
        raise ValueError(f"tokens.count does not count for provider '{provider}'")
    request.setdefault("parameters", {}).setdefault("max_output_tokens", 1)     # required by the adaptation, unused by the count
    body = _body_of(_adapt_request(request, provider))
    headers = {"anthropic-version": ANTHROPIC_VERSION, "Content-Type": "application/json"}
    if api_key:
        headers["x-api-key"] = api_key
    async with httpx.AsyncClient(timeout=60) as client:
        resp = await post_with_retry(client, endpoint.rstrip("/") + "/messages/count_tokens", headers=headers, json=body)
    if not resp.is_success:
        raise ValueError(f"Anthropic token count failed ({resp.status_code})")
    return {"input_tokens": int(resp.json().get("input_tokens", 0))}
# </brique:capacity>
