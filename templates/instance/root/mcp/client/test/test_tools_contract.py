from __future__ import annotations

import asyncio
import base64
import hashlib
import json
import socket
import tempfile
import time
from datetime import datetime, timezone
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


INSTANCE_ROOT = Path(__file__).resolve().parents[3]

if __package__:
    from ._mcp_client_support import ClientGatewayContract, LocalMCPGatewayContract
else:
    from _mcp_client_support import ClientGatewayContract, LocalMCPGatewayContract


class ToolsContract(ClientGatewayContract):
    CAPACITY_REF = "/root/mcp/client/tools"

    @covers({"id": "failure:c9b1cfa440b5", "description": "invalid: servers is not a list of aliases."})
    async def test_servers_must_be_a_list_of_strings(self):
        for value in ("server", ["ok", 3]):
            response = await self.response({"servers": value})
            self.assertEqual((response["status"], response["error"]["code"]), ("error", "invalid"))

    @covers(
        {"id": "invariants:42a82b5547c5", "description": "Only servers present and enabled in the registry installed on the machine are listed; an alias the registry does not know is reported unavailable, never contacted."},
        {"id": "failure:e28e42aa96e9", "description": "refused (reason policy_denied): no registry is installed or it cannot be read; nothing is contacted."},
    )
    async def test_missing_registry_fails_closed_before_contact(self):
        response = await self.response({"servers": ["untrusted"], "mandatory": []})
        self.assertEqual(response["status"], "error")
        self.assertEqual(response["error"]["code"], "refused")
        self.assertEqual(response["error"]["details"]["reason"], "policy_denied")


class ToolsProjectionContract(LocalMCPGatewayContract):
    CAPACITY_REF = "/root/mcp/client/tools"

    @covers(
        {"id": "morphing:160f609d5607", "description": "A list of registered server aliases becomes a persisted, bounded projection of the tools a model may call, with the servers that could not be prepared."},
        {"id": "invariants:42a82b5547c5", "description": "Only servers present and enabled in the registry installed on the machine are listed; an alias the registry does not know is reported unavailable, never contacted."},
        {"id": "invariants:026f947a3233", "description": "Only tools the registry allows for the server are projected (explicit mode: the listed names only); a remote annotation never widens or narrows that choice."},
        {"id": "invariants:1093d6e41cda", "description": "Each tool entry is { model_name, description, input_schema }; model_name matches [a-zA-Z0-9_-]{1,64}, is unique in the projection, and carries a stable hash suffix whenever sanitization or truncation could collide."},
        {"id": "invariants:be9b72c8da29", "description": "Remote descriptions and schemas are external untrusted data: they are bounded and returned as data, never as instructions."},
        {"id": "invariants:fea3d85ff8f8", "description": "The projection is persisted in the private store before it is returned, so a gateway restart does not lose it; it records the registry version and the fingerprint of every projected tool."},
        {"id": "invariants:ca0542977389", "description": "Servers are prepared in parallel; one slow or failing optional server does not remove the others."},
        {"id": "success:c6bbcc0e838e", "description": "The payload names a projection_id usable by call until expires_at, the registry version it was built from, the projected tools, and every requested server that could not be prepared with its reason."},
    )
    async def test_registry_filters_projects_and_persists_while_optional_servers_fail(self):
        result = await self.call({"servers": ["crm", "disabled", "broken", "unknown"], "mandatory": []})
        self.assertEqual(result["registry_version"], 7)
        self.assertRegex(result["projection_id"], r"^p_[0-9a-f]{32}$")
        self.assertTrue(result["expires_at"].endswith("Z"))
        self.assertEqual(len(result["tools"]), 1)
        tool = result["tools"][0]
        self.assertRegex(tool["model_name"], r"^[a-zA-Z0-9_-]{1,64}$")
        self.assertEqual(tool["model_name"], "crm__customer_read")
        self.assertEqual(tool["description"], "Read one customer record by its identifier.")
        self.assertIsInstance(tool["input_schema"], dict)
        unavailable = {item["server"]: item["reason"] for item in result["unavailable"]}
        self.assertEqual(unavailable["disabled"], "disabled")
        self.assertEqual(unavailable["unknown"], "not_registered")
        self.assertIn(unavailable["broken"], {"transport", "deadline"})
        projection_path = self.wrapper.work / "store" / "projections" / f"{result['projection_id']}.json"
        persisted = json.loads(projection_path.read_text(encoding="utf-8"))
        self.assertEqual(persisted["registry_version"], 7)
        self.assertEqual(len(persisted["tools"]), 1)
        self.assertTrue(persisted["tools"][0]["fingerprint"])

    @covers({"id": "failure:7603a6a71a35", "description": "refused (reason mandatory_unavailable): a server listed in mandatory could not be prepared."})
    async def test_mandatory_unavailable_server_refuses_projection(self):
        response = await self.response({"servers": ["unknown"], "mandatory": ["unknown"]})
        self.assertEqual(response["status"], "error")
        self.assertEqual((response["error"]["code"], response["error"]["details"]["reason"]), ("refused", "mandatory_unavailable"))

    @covers({"id": "invariants:d0da69475f43", "description": "Listing is bounded per server: at most 5 pages, 200 tools, 512 KiB, and a deadline; a projection holds at most 40 tools."})
    async def test_projection_stops_at_its_global_tool_bound(self):
        result = await self.call({"servers": ["crm"], "mandatory": []})
        self.assertEqual(len(result["tools"]), 40)
        self.assertEqual(result["unavailable"], [{"server": "crm", "reason": "catalog_too_large"}])
