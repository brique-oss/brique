"""Loopback provider for nominal-engine experiments involving inference.

The engine, DSL, wrapper and provider adapter remain real. Only the provider's
HTTP endpoint is substituted. Use in an isolated experimental Instance: the
model configuration is restored and its owning wrappers restarted on exit.
"""
from __future__ import annotations

import asyncio
import copy
import json
from contextlib import asynccontextmanager
from pathlib import Path


class LocalInference:
    def __init__(self):
        self.requests = []
        self.outputs = []
        self.errors = []

    async def serve(self, reader, writer):
        try:
            head = (await reader.readuntil(b"\r\n\r\n")).decode("ascii")
            lines = head.split("\r\n")
            method, path, _ = lines[0].split(" ", 2)
            headers = dict(line.split(":", 1) for line in lines[1:] if ":" in line)
            length = int(next(value.strip() for key, value in headers.items() if key.lower() == "content-length"))
            body = json.loads(await reader.readexactly(length))
            self.requests.append({"method": method, "path": path, "body": body})
            if not self.outputs:
                raise AssertionError("unexpected inference request")
            output = self.outputs.pop(0)
            if isinstance(output, Exception):
                status, response = 400, {"error": {"message": str(output), "type": "invalid_request_error"}}
            else:
                text = output if isinstance(output, str) else json.dumps(output, ensure_ascii=False)
                status = 200
                if path.endswith("/messages"):
                    response = {"id": "msg_contract", "type": "message", "role": "assistant", "model": body["model"],
                                "content": [{"type": "text", "text": text}], "stop_reason": "end_turn",
                                "usage": {"input_tokens": 9, "output_tokens": 3}}
                elif path.endswith("/chat/completions"):
                    response = {"id": "chatcmpl-contract", "object": "chat.completion", "created": 1,
                                "model": body["model"], "choices": [{"index": 0, "message": {"role": "assistant", "content": text}, "finish_reason": "stop"}],
                                "usage": {"prompt_tokens": 9, "completion_tokens": 3, "total_tokens": 12}}
                else:
                    raise AssertionError(f"unexpected provider path {path}")
        except Exception as exc:
            self.errors.append(str(exc))
            status, response = 400, {"error": {"message": str(exc), "type": "invalid_request_error"}}
        payload = json.dumps(response).encode()
        try:
            writer.write(f"HTTP/1.1 {status} {'OK' if status == 200 else 'Bad Request'}\r\nContent-Type: application/json\r\nContent-Length: {len(payload)}\r\nConnection: close\r\n\r\n".encode() + payload)
            await writer.drain()
        finally:
            writer.close()
            await writer.wait_closed()


@asynccontextmanager
async def local_inference(engine, instance_root: Path):
    """Install two named local provider connections with explicit level mappings."""
    provider = LocalInference()
    server = await asyncio.start_server(provider.serve, "127.0.0.1", 0)
    base = f"http://127.0.0.1:{server.sockets[0].getsockname()[1]}"
    context = "/root/llm"
    configuration = {"default_provider": "contract-anthropic", "default_level": "fast", "providers": {
        "contract-anthropic": {"connection": {"protocol": "anthropic", "base_url": base + "/anthropic", "authentication": "none"},
                               "levels": {"fast": {"model": "claude-haiku-contract"}, "standard": {"model": "claude-sonnet-contract"}}},
        "contract-chat": {"connection": {"protocol": "openai-chat", "base_url": base + "/chat", "authentication": "none"},
                          "levels": {"fast": {"model": "gpt-4o-mini"}, "deep": {"model": "gpt-5-mini", "effort": "high"}}},
    }}
    wrappers = set()
    for capacity in ("infer.resolve", "infer.configured", "infer.request", "tokens.count"):
        descriptor = json.loads((instance_root / "llm" / "capacity" / f"{capacity}.json").read_text(encoding="utf-8"))
        wrappers.add(descriptor["brique"]["wrapper"])

    async def restart():
        for wrapper in sorted(wrappers):
            await engine.call_capacity(f"{context}/wrapper.restart", {"name": wrapper}, to_type="execution", timeout_s=120)

    original = None
    installed = False
    try:
        original = await engine.matter_read("model_configuration", context)
        await engine.matter_write("model_configuration", content=configuration, expected_revision=original.revision, context=context)
        installed = True
        await restart()
        selected = await engine.call_capacity(f"{context}/infer.resolve", {})
        if (selected["provider"], selected["model"]) != ("contract-anthropic", "claude-haiku-contract"):
            raise RuntimeError("the experimental inference configuration did not become active")
        yield provider
    finally:
        try:
            if installed:
                current = await engine.matter_read("model_configuration", context)
                if current.content != configuration:
                    raise RuntimeError("model configuration changed concurrently during validation; refusing to overwrite it")
                await engine.matter_write("model_configuration", content=copy.deepcopy(original.content), expected_revision=current.revision, context=context)
                await restart()
        finally:
            server.close()
            await server.wait_closed()
