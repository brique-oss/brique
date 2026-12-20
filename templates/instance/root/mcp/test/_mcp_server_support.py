from __future__ import annotations

import asyncio
import http.client
import json
from pathlib import Path
from typing import Any

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[2]


class McpServerContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/mcp/brique.intention"

    async def configure_experiment(self):
        self.forwarded = []

        async def target(_port, params):
            if self._testMethodName == "test_engine_error_is_returned_as_mcp_error":
                raise FakeEngineError("unavailable", "target unavailable")
            self.forwarded.append(params)
            return {"accepted": True, "echo": params}

        self.engine.substitute("/root/example/echo", target)

    @staticmethod
    def _decode(body: bytes) -> dict[str, Any]:
        text = body.decode("utf-8")
        if text.startswith("event:"):
            data = next(line[6:] for line in text.splitlines() if line.startswith("data: "))
            return json.loads(data)
        return json.loads(text)

    @staticmethod
    def _request(payload: dict[str, Any], session: str = "") -> tuple[int, dict[str, str], dict[str, Any]]:
        connection = http.client.HTTPConnection("127.0.0.1", 18210, timeout=5)
        headers = {"Content-Type": "application/json", "Accept": "application/json, text/event-stream"}
        if session:
            headers["Mcp-Session-Id"] = session
        connection.request("POST", "/mcp", json.dumps(payload), headers)
        response = connection.getresponse()
        body = response.read()
        result_headers = {key.lower(): value for key, value in response.getheaders()}
        connection.close()
        decoded = {} if not body else McpServerContract._decode(body)
        return response.status, result_headers, decoded

    async def mcp(self, payload: dict[str, Any], session: str = ""):
        for attempt in range(20):
            try:
                return await asyncio.to_thread(self._request, payload, session)
            except ConnectionRefusedError:
                if attempt == 19:
                    raise
                await asyncio.sleep(0.05)

    async def initialize(self) -> str:
        status, headers, response = await self.mcp({
            "jsonrpc": "2.0", "id": 1, "method": "initialize",
            "params": {"protocolVersion": "2024-11-05", "capabilities": {}, "clientInfo": {"name": "contract", "version": "1"}},
        })
        self.assertEqual(status, 200)
        self.assertEqual(response["result"]["protocolVersion"], "2024-11-05")
        return headers["mcp-session-id"]
