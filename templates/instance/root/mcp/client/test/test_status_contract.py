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


class StatusContract(ClientGatewayContract):
    CAPACITY_REF = "/root/mcp/client/status"

    @covers(
        {"id": "morphing:8d1d313321b0", "description": "A call_id becomes the gateway's authoritative account of that call."},
        {"id": "invariants:299d6df38428", "description": "Read only: status never reserves, sends or changes an attempt."},
        {"id": "invariants:a95d7bba3354", "description": "known false means the gateway holds no reservation for the call_id: a call that may be attempted under the current policy."},
        {"id": "success:ba2161a3d262", "description": "The payload says known, and when known the attempt_id, state, reason, transmission and, for a terminal state, the bounded result."},
    )
    async def test_unknown_call_is_reported_without_creating_it(self):
        first = await self.call({"call_id": "never-seen"})
        second = await self.call({"call_id": "never-seen"})
        self.assertEqual(first, second)
        self.assertEqual(first, {"call_id": "never-seen", "known": False})

    @covers({"id": "failure:40f18dc9bde4", "description": "invalid: call_id missing or not [A-Za-z0-9_.-]{1,128}."})
    async def test_invalid_call_id_is_typed(self):
        for value in ("", "contains a space", "x" * 129):
            response = await self.response({"call_id": value})
            self.assertEqual((response["status"], response["error"]["code"]), ("error", "invalid"))


class StatusRestartContract(ClientGatewayContract):
    CAPACITY_REF = "/root/mcp/client/status"

    async def prepare_wrapper(self, wrapper):
        journal = wrapper.work / "store" / "journal"
        journal.mkdir(parents=True, exist_ok=True)
        now = datetime.now(timezone.utc).isoformat().replace("+00:00", "Z")
        attempts = [
            {"call_id": "reserved-call", "attempt_id": "a-reserved", "state": "reserved", "transmission": "none", "origin": "agentic", "server": "s", "tool": "t", "request_hash": "h1", "registry_version": 1, "reserved_at": now, "at": now},
            {"call_id": "transmitting-call", "attempt_id": "a-transmitting", "state": "transmitting", "transmission": "possible", "origin": "agentic", "server": "s", "tool": "t", "request_hash": "h2", "registry_version": 1, "reserved_at": now, "at": now},
        ]
        (journal / "attempts.jsonl").write_text(
            "".join(json.dumps(attempt, separators=(",", ":")) + "\n" for attempt in attempts),
            encoding="utf-8",
        )

    @covers({"id": "invariants:5a5be1efc326", "description": "A state reserved or transmitting found at startup has already been reconciled: reserved without transmitting becomes failed_before_transmission, transmitting becomes outcome_unknown. status never reports a possibly transmitted call as unsent."})
    async def test_startup_reconciles_unsent_and_possibly_sent_attempts(self):
        reserved = await self.call({"call_id": "reserved-call"})
        transmitting = await self.call({"call_id": "transmitting-call"})
        self.assertEqual(
            (reserved["state"], reserved["reason"], reserved["transmission"]),
            ("failed_before_transmission", "restart", "none"),
        )
        self.assertEqual(
            (transmitting["state"], transmitting["reason"], transmitting["transmission"]),
            ("outcome_unknown", "restart", "possible"),
        )
