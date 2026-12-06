from __future__ import annotations

import json





def _adapt_request(request: dict) -> dict:
    from provider_sdk import _body
    return _body(request, "openai", True)


def _options_body(request: dict) -> dict:
    model = request.get("model")
    messages = request.get("messages", [])
    parameters = request.get("parameters") or {}
    requirements = request.get("requirements") or {}
    output = request.get("output") or {}

    body: dict = {
        "model": model,
        "input": [
            {"role": m.get("role"), "content": m.get("content")}
            for m in messages
        ],
    }

    if "temperature" in parameters and parameters["temperature"] is not None:
        body["temperature"] = parameters["temperature"]
    if "top_p" in parameters and parameters["top_p"] is not None:
        body["top_p"] = parameters["top_p"]
    if "max_output_tokens" in parameters and parameters["max_output_tokens"] is not None:
        body["max_output_tokens"] = parameters["max_output_tokens"]
    if parameters.get("stop") is not None:
        raise ValueError(
            "request.parameters.stop has no direct mapping in the OpenAI Responses API "
            "contract used by this capacity"
        )

    reasoning = requirements.get("reasoning")
    if reasoning:
        body["reasoning"] = {"effort": reasoning}

    output_format = output.get("format") or "text"
    if output_format == "text":
        body["text"] = {"format": {"type": "text"}}
    elif output_format == "json":
        body["text"] = {"format": {"type": "json_object"}}
    elif output_format == "json_schema":
        body["text"] = {
            "format": {
                "type": "json_schema",
                "name": "brique_response",
                "schema": output.get("schema"),
                "strict": True,
            }
        }
    else:
        raise ValueError(f"unsupported output.format for OpenAI adapter: {output_format}")

    return body


def _normalize_response(provider_response: dict, duration_ms: int, output_format: str) -> dict:
    status = provider_response.get("status")
    if status in ("failed", "cancelled"):
        raise ValueError(f"OpenAI inference ended with status '{status}'")

    texts = []
    for item in provider_response.get("output", []):
        for block in item.get("content", []):
            if block.get("type") == "output_text":
                texts.append(block.get("text", ""))
    raw_text = "".join(texts)

    if output_format in ("json", "json_schema"):
        content = json.loads(raw_text) if raw_text else None
    else:
        content = raw_text

    if status == "completed":
        finish_reason = "stop"
    elif status == "incomplete":
        finish_reason = (provider_response.get("incomplete_details") or {}).get("reason")
    else:
        finish_reason = status

    usage = provider_response.get("usage") or {}

    return {
        "output": {
            "format": output_format,
            "content": content,
        },
        "resolved": {
            "provider": "openai",
            "model": provider_response.get("model"),
        },
        "usage": {
            "input_tokens": usage.get("input_tokens"),
            "output_tokens": usage.get("output_tokens"),
            "total_tokens": usage.get("total_tokens"),
        },
        "finish_reason": finish_reason,
        "duration_ms": duration_ms,
    }
