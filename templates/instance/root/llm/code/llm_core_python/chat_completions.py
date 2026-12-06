from __future__ import annotations

import json





def _adapt_request(request: dict) -> dict:
    from provider_sdk import _body
    return _body(request, "mistral", False)


def _options_body(request: dict) -> dict:
    model = request.get("model")
    messages = request.get("messages", [])
    parameters = request.get("parameters") or {}
    requirements = request.get("requirements") or {}
    output = request.get("output") or {}

    body: dict = {
        "model": model,
        "messages": [
            {"role": m.get("role"), "content": m.get("content")}
            for m in messages
        ],
    }

    if "max_output_tokens" in parameters and parameters["max_output_tokens"] is not None:
        body["max_tokens"] = parameters["max_output_tokens"]
    if "temperature" in parameters and parameters["temperature"] is not None:
        body["temperature"] = parameters["temperature"]
    if "top_p" in parameters and parameters["top_p"] is not None:
        body["top_p"] = parameters["top_p"]
    if parameters.get("stop") is not None:
        body["stop"] = parameters["stop"]

    reasoning = requirements.get("reasoning")
    if reasoning:
        body["reasoning_effort"] = reasoning

    output_format = output.get("format") or "text"
    if output_format == "text":
        pass
    elif output_format == "json":
        body["response_format"] = {"type": "json_object"}
    elif output_format == "json_schema":
        body["response_format"] = {
            "type": "json_schema",
            "json_schema": {"name": "brique_response", "schema": output.get("schema")},
        }
    else:
        raise ValueError(f"unsupported output.format for Chat Completions: {output_format}")

    return body


def _normalize_response(provider_response: dict, duration_ms: int, output_format: str, provider: str = "mistral") -> dict:
    choice = (provider_response.get("choices") or [{}])[0]
    message = choice.get("message") or {}
    raw_content = message.get("content")

    if isinstance(raw_content, list):
        raw_text = "".join(
            chunk.get("text", "") for chunk in raw_content if isinstance(chunk, dict)
        )
    else:
        raw_text = raw_content or ""

    if output_format in ("json", "json_schema"):
        content = json.loads(raw_text) if raw_text else None
    else:
        content = raw_text

    usage = provider_response.get("usage") or {}

    return {
        "output": {
            "format": output_format,
            "content": content,
        },
        "resolved": {
            "provider": provider,
            "model": provider_response.get("model"),
        },
        "usage": {
            "input_tokens": usage.get("prompt_tokens"),
            "output_tokens": usage.get("completion_tokens"),
            "total_tokens": usage.get("total_tokens"),
        },
        "finish_reason": choice.get("finish_reason"),
        "duration_ms": duration_ms,
    }
