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


class McpInitializeContract(McpServerContract):
    CAPACITY_REF = '/root/mcp/mcp.initialize'

    @covers(
        {"id": "invariants:aba577ea1632", "description": "The MCP protocol fields remain conformant with protocol version 2024-11-05."},
        {"id": "success:d8f0e0ae8176", "description": "The response includes a valid protocol_version, server_info, and capabilities."},
        capacity="/root/mcp/mcp.initialize",
    )
    async def test_initialize_negotiates_the_declared_protocol(self):
        session = await self.initialize()
        self.assertTrue(session)

    @covers(
        {"id": "morphing:64bfc7e59783", "description": "An MCP initialize request becomes a negotiated session that advertises the Brique tools and framework resource."},
        {"id": "invariants:decb8cb0ae6d", "description": "Initialization does not read or modify the framework: clients retrieve it explicitly through brique.bootstrap or brique://framework."},
        {"id": "success:a560fa24fb11", "description": "The initialized session lists brique.bootstrap and brique, and advertises brique://framework as a text/markdown resource."},
        capacity="/root/mcp/mcp.initialize",
    )
    async def test_initialized_session_advertises_bootstrap_tools_and_framework_resource(self):
        session = await self.initialize()
        _, _, tools = await self.mcp({"jsonrpc": "2.0", "id": 5, "method": "tools/list", "params": {}}, session)
        _, _, resources = await self.mcp({"jsonrpc": "2.0", "id": 6, "method": "resources/list", "params": {}}, session)
        self.assertEqual({item["name"] for item in tools["result"]["tools"]}, {"brique.bootstrap", "brique"})
        framework = next(item for item in resources["result"]["resources"] if item["uri"] == "brique://framework")
        self.assertEqual(framework["mimeType"], "text/markdown")
        self.assertFalse(any(item["kind"] == "matter_read" for item in self.engine.observations))

    @covers(
        {"id": "failure:ce11d8dff966", "description": "A malformed initialize request is rejected as an MCP protocol error and never returned as a successful initialization."},
        capacity="/root/mcp/mcp.initialize",
    )
    async def test_malformed_initialize_is_never_a_successful_initialization(self):
        status, headers, response = await self.mcp({
            "jsonrpc": "2.0", "id": 7, "method": "initialize", "params": "not-an-object",
        })
        self.assertEqual(status, 200)
        self.assertIn("error", response)
        self.assertNotIn("result", response)
