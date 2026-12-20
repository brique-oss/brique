from __future__ import annotations

import asyncio
import http.client
import json
from pathlib import Path
from typing import Any

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[2]

if __package__:
    from ._mcp_server_support import McpServerContract
else:
    from _mcp_server_support import McpServerContract


class BriqueIntentionContract(McpServerContract):
    CAPACITY_REF = '/root/mcp/brique.intention'

    @covers(
        {"id": "morphing:83ddc17d6919", "description": "An MCP message carrying a Brique intention becomes an MCP response carrying the Brique engine result."},
        {"id": "invariants:4b86c7a05610", "description": "The intention is forwarded to Brique without modification."},
        {"id": "invariants:a3faa8df14f1", "description": "The Brique response semantic content is preserved without alteration in the MCP wrapper."},
        {"id": "success:a37f9a37484b", "description": "The LLM receives a valid MCP response containing the Brique engine response payload."},
    )
    async def test_tool_call_crosses_mcp_and_preserves_engine_response(self):
        session = await self.initialize()
        status, _, response = await self.mcp({
            "jsonrpc": "2.0", "id": 2, "method": "tools/call",
            "params": {"name": "brique", "arguments": {"to": {"context": "/root/example", "cap": "echo", "type": "user"}, "params": {"value": 7}}},
        }, session)
        self.assertEqual(status, 200)
        content = json.loads(response["result"]["content"][0]["text"])
        self.assertEqual(content, {"accepted": True, "echo": {"value": 7}})
        self.assertEqual(self.forwarded, [{"value": 7}])

    @covers({"id": "failure:47a75076baa9", "description": "The capacity fails when the MCP message does not carry a valid Brique intention."})
    async def test_empty_intention_is_rejected(self):
        session = await self.initialize()
        status, _, response = await self.mcp({
            "jsonrpc": "2.0", "id": 3, "method": "tools/call",
            "params": {"name": "brique", "arguments": {}},
        }, session)
        self.assertEqual(status, 200)
        self.assertIn("error", response)

    @covers({"id": "failure:1e177445c084", "description": "The capacity fails when the Brique engine returns an error or times out."})
    async def test_engine_error_is_returned_as_mcp_error(self):
        session = await self.initialize()
        status, _, response = await self.mcp({
            "jsonrpc": "2.0", "id": 4, "method": "tools/call",
            "params": {"name": "brique", "arguments": {"to": {"context": "/root/example", "cap": "echo", "type": "user"}, "params": {"value": 7}}},
        }, session)
        self.assertEqual(status, 200)
        self.assertIn("error", response)
        self.assertEqual(self.forwarded, [])
