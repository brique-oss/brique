from __future__ import annotations

import asyncio
import hashlib
import json
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


INSTANCE_ROOT = Path(__file__).resolve().parents[2]
CONFIGURATION = {
    "default_provider": "anthropic",
    "default_level": "fast",
    "providers": {
        "anthropic": {
            "levels": {
                "fast": {"model": "claude-haiku-test", "effort": "low"},
                "deep": {"model": "claude-deep-test", "effort": "high"},
            }
        }
    },
}

if __package__:
    from ._llm_contract_support import LlmContract, CONFIGURATION
else:
    from _llm_contract_support import LlmContract, CONFIGURATION


class TokensCountContract(LlmContract):
    CAPACITY_REF = "/root/llm/tokens.count"

    @covers({"id": "invariants:b7aa57352f36", "description": "The selected provider must have a saved connection using the Anthropic Messages protocol."})
    async def test_requires_saved_anthropic_connection(self):
        response = await self.response({"provider": "anthropic", "request": {"provider": "anthropic", "model": "claude-haiku-test", "messages": []}})
        self.assertEqual(response["status"], "error")
        self.assertEqual(response["error"]["details"]["reason"], "missing_connection")


class TokensCountProviderContract(LlmContract):
    CAPACITY_REF = "/root/llm/tokens.count"

    async def configure_experiment(self):
        self.requests = []
        self.status = 200
        self.count_answer = {"input_tokens": 37}

        async def connected(reader, writer):
            head = await reader.readuntil(b"\r\n\r\n")
            lines = head.decode("ascii").split("\r\n")
            method, path, _ = lines[0].split(" ", 2)
            headers = {}
            for line in lines[1:]:
                if ":" in line:
                    key, value = line.split(":", 1)
                    headers[key.lower()] = value.strip()
            body = await reader.readexactly(int(headers.get("content-length", "0")))
            self.requests.append({"method": method, "path": path, "headers": headers, "body": json.loads(body)})
            payload = json.dumps(self.count_answer if self.status == 200 else {"error": {"message": self.provider_message}}).encode()
            reason = "OK" if self.status == 200 else "Bad Request"
            writer.write(f"HTTP/1.1 {self.status} {reason}\r\nContent-Type: application/json\r\nContent-Length: {len(payload)}\r\nConnection: close\r\n\r\n".encode() + payload)
            await writer.drain()
            writer.close()
            await writer.wait_closed()

        self.server = await asyncio.start_server(connected, "127.0.0.1", 0)
        port = self.server.sockets[0].getsockname()[1]
        configured = json.loads(json.dumps(CONFIGURATION))
        configured["providers"]["anthropic"]["connection"] = {
            "protocol": "anthropic", "base_url": f"http://127.0.0.1:{port}", "authentication": "none",
        }
        view = await self.port.matter_read("model_configuration", context="/root/llm")
        await self.port.matter_write("model_configuration", content=configured, expected_revision=view.revision, context="/root/llm")

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            self.server.close()
            await self.server.wait_closed()

    @staticmethod
    def request():
        return {"provider": "anthropic", "model": "claude-haiku-test", "messages": [{"role": "user", "content": "hello"}],
                "requirements": {}, "parameters": {"max_output_tokens": 100, "temperature": 0.2}}

    @covers(
        {"id": "morphing:f99c1d7c6191", "description": "A canonical request becomes the number of input tokens its provider counts for it."},
        {"id": "invariants:75a0fd7d65d6", "description": "No inference is run and nothing is generated."},
        {"id": "invariants:e922161f8a15", "description": "The request is a transit value: no Matter is read, written or created, and nothing is persisted."},
    )
    async def test_exact_provider_count_uses_count_endpoint_without_inference_or_persistence(self):
        self.engine.observations.clear()
        before = self.engine.snapshot()
        result = await self.call({"provider": "anthropic", "request": self.request()})
        self.assertEqual(result, {"input_tokens": 37})
        self.assertEqual(self.engine.snapshot(), before)
        self.assertEqual(len(self.requests), 1)
        request = self.requests[0]
        self.assertEqual((request["method"], request["path"]), ("POST", "/messages/count_tokens"))
        self.assertEqual(request["headers"]["anthropic-version"], "2023-06-01")
        self.assertNotIn("max_tokens", request["body"])
        self.assertNotIn("temperature", request["body"])
        self.assertEqual(request["body"]["messages"][0]["content"], "hello")
        self.assertFalse(any(item.get("kind", "").startswith("matter_") for item in self.engine.observations))

    @covers({"id": "invariants:b7aa57352f36", "description": "The selected provider must have a saved connection using the Anthropic Messages protocol."})
    async def test_request_provider_and_explicit_provider_must_agree(self):
        request = self.request()
        for provided in (None, "anthropic"):
            with self.subTest(provided=provided):
                params = {"request": request}
                if provided is not None:
                    params["provider"] = provided
                self.assertEqual(await self.call(params), {"input_tokens": 37})
        request["provider"] = None
        request["parameters"].pop("max_output_tokens")
        self.assertEqual(await self.call({"provider": "anthropic", "request": request}), {"input_tokens": 37})
        posted = len(self.requests)
        for request_provider, provided in (("anthropic", "other"), (None, None), (" ", None), (42, None)):
            with self.subTest(request_provider=request_provider, provided=provided):
                request["provider"] = request_provider
                response = await self.response({"provider": provided, "request": request})
                self.assertEqual(response["status"], "error")
        self.assertEqual(len(self.requests), posted)

    @covers({"id": "morphing:f99c1d7c6191", "description": "A canonical request becomes the number of input tokens its provider counts for it."})
    async def test_invalid_provider_counts_are_errors(self):
        for answer, expected in (({"input_tokens": 37}, 37), ({"input_tokens": 37.5}, 37), ({}, 0)):
            with self.subTest(answer=answer):
                self.count_answer = answer
                self.assertEqual(await self.call({"request": self.request()}), {"input_tokens": expected})
        for answer in ({"input_tokens": None}, {"input_tokens": "37"}, {"input_tokens": True}, [], "bad response"):
            with self.subTest(answer=answer):
                self.count_answer = answer
                response = await self.response({"request": self.request()})
                self.assertEqual(response["status"], "error")

    @covers({"id": "invariants:34a4b7ab1fad", "description": "An HTTP refusal reports the provider status, and the provider's own message in details.provider_message (at most 300 characters, secrets masked)."})
    async def test_http_refusal_reports_provider_status(self):
        self.status = 400
        token = "sk-contract-" + "a" * 40
        self.provider_message = "denied " + token + " " + "detail " * 100
        response = await self.response({"provider": "anthropic", "request": self.request()})
        self.assertEqual(response["status"], "error")
        self.assertEqual((response["error"]["code"], response["error"]["details"]["reason"], response["error"]["details"]["status"]),
                         ("inference", "provider_refused", 400))
        message = response["error"]["details"]["provider_message"]
        self.assertTrue(message.startswith("denied "))
        self.assertIn("[redacted]", message)
        self.assertNotIn(token, message)
        self.assertEqual(len(message), 300)

    @covers({"id": "invariants:1f2f71588a47", "description": "A provider that was not reached (connection refused, timeout) is code inference, details.reason provider_unreachable."})
    async def test_unreachable_provider_is_classified_as_inference_error(self):
        self.server.close()
        await self.server.wait_closed()
        response = await self.response({"provider": "anthropic", "request": self.request()})
        self.assertEqual((response["status"], response["error"]["code"]), ("error", "inference"))
        self.assertEqual(response["error"]["details"]["reason"], "provider_unreachable")
        self.assertNotIn("status", response["error"]["details"])
        self.assertEqual(self.requests, [])
