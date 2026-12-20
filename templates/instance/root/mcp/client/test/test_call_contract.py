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


class CallContract(ClientGatewayContract):
    CAPACITY_REF = "/root/mcp/client/call"

    @covers({"id": "failure:abae0e9c17c2", "description": "invalid: call_id missing or not [A-Za-z0-9_.-]{1,128}, origin missing or unknown, or the parameters of the origin missing."})
    async def test_invalid_identity_and_origin_are_typed(self):
        requests = [
            {},
            {"call_id": "bad id", "origin": "agentic"},
            {"call_id": "c1", "origin": "unknown"},
            {"call_id": "c1", "origin": "agentic"},
            {"call_id": "c1", "origin": "plan"},
        ]
        for params in requests:
            response = await self.response(params)
            self.assertEqual(response.get("status"), "error", (params, response))
            self.assertEqual(response["error"]["code"], "invalid", (params, response))


class CallPlanContract(LocalMCPGatewayContract):
    CAPACITY_REF = "/root/mcp/client/call"

    def plan(self, call_id, tool="customer_read", arguments=None, server="crm"):
        return {
            "call_id": call_id,
            "origin": "plan",
            "server": server,
            "tool": tool,
            "arguments": {"customer_id": "42"} if arguments is None else arguments,
        }

    @covers(
        {"id": "morphing:0d3aed26b669", "description": "A requested tool call becomes one recorded attempt with a classified outcome and a bounded result."},
        {"id": "invariants:12c6b1cc2307", "description": "Exactly two kinds of caller are admitted. origin agentic: the envelope must verify with the registry's Ed25519 public key under the domain BRIQUE-MCP-AUTHORITY-V1, be unexpired, and its claims must equal call_id, projection_id, tool and the sha256 of arguments_json. origin plan: the address the engine set as the origin of the call (context and capacity) must be listed in the registry's plans. Anything else is refused, whatever it claims."},
        {"id": "invariants:44c29e52220c", "description": "Server and remote tool come from trusted state only: for agentic, the persisted projection resolves tool (a model-visible name); for plan, server and tool (a remote name) are checked against the registry. A model-provided server, endpoint or credential is never used."},
        {"id": "invariants:155f35f19767", "description": "The call_id is reserved durably (written and flushed) before anything is sent, and transmitting is recorded durably before the request is written. At most one tools/call is sent per call_id."},
        {"id": "invariants:5f4a75ccb26f", "description": "The same call_id with the same envelope (or the same plan request) returns the existing attempt and its outcome; the same call_id with a different envelope or request is refused."},
        {"id": "success:271874b76a74", "description": "The payload carries call_id, attempt_id, state among completed, remote_error, outcome_unknown, refused, failed_before_transmission, the reason when state is not completed, transmission among none, possible, complete, the bounded result when one was received, and the registry version used."},
        {"id": "failure:f2215ecf97e0", "description": "A refusal decided by the gateway is not an error response: it is state refused with reason among policy_denied, disclosure_denied, invalid_arguments, projection_stale, overloaded, authentication_required."},
    )
    async def test_registered_plan_is_durable_idempotent_and_bound_to_its_request(self):
        request = self.plan("plan-once")
        first = await self.call(request)
        second = await self.call(request)
        changed = await self.call(self.plan("plan-once", arguments={"customer_id": "7"}))
        self.assertEqual((first["state"], first["transmission"], first["registry_version"]), ("completed", "complete", 7))
        self.assertEqual(second, first)
        self.assertEqual((changed["state"], changed["reason"], changed["transmission"]), ("refused", "policy_denied", "none"))
        journal = (self.wrapper.work / "store" / "journal" / "attempts.jsonl").read_text(encoding="utf-8")
        states = [json.loads(line)["state"] for line in journal.splitlines()]
        self.assertEqual(states, ["reserved", "transmitting", "completed"])

        intruder = self.engine.port("intruder", self.context)
        refused = await intruder.call_capacity(self.CAPACITY_REF, self.plan("unregistered-plan"))
        self.assertEqual((refused["state"], refused["reason"]), ("refused", "policy_denied"))
        agentic = await self.call({"call_id": "bad-envelope", "origin": "agentic", "envelope": "bad.signature", "projection_id": "p_" + "0" * 32, "tool": "crm__customer_read", "arguments_json": "{}"})
        self.assertEqual((agentic["state"], agentic["reason"]), ("refused", "policy_denied"))

    @covers(
        {"id": "invariants:b5bea3e28f13", "description": "Arguments are at most 64 KiB, must validate against the projected input schema, must not contain a field the registry denies for the tool, and must not contain a secret value held by the gateway."},
    )
    async def test_arguments_are_schema_checked_bounded_and_disclosure_filtered(self):
        invalid = await self.call(self.plan("invalid-schema", arguments={}))
        denied = await self.call(self.plan("denied-field", arguments={"customer_id": "42", "password": "never"}))
        oversized = await self.call(self.plan("oversized", arguments={"customer_id": "42", "padding": "x" * 70000}))
        self.assertEqual((invalid["reason"], denied["reason"], oversized["reason"]), ("invalid_arguments", "disclosure_denied", "invalid_arguments"))
        self.assertTrue(all(result["state"] == "refused" for result in (invalid, denied, oversized)))

    @covers(
        {"id": "invariants:303b2b371fbc", "description": "A tools/call answered with isError true is remote_error, a definite tool result. A JSON-RPC error from the server is remote_error with reason protocol."},
        {"id": "invariants:31e1e5d882f0", "description": "A transport failure is failed_before_transmission only when the transport proves that no request byte was written; otherwise it is outcome_unknown. A deadline after the request may have left is outcome_unknown with reason deadline."},
        {"id": "invariants:a085a7817ea7", "description": "No automatic retry of a call that may have been transmitted."},
        {"id": "invariants:da413b69b7d1", "description": "The result is bounded: at most 256 KiB inline; non-text content blocks are replaced by a description; beyond the limit the result is truncated with truncated true, never silently."},
    )
    async def test_remote_errors_deadlines_and_large_results_are_classified_and_bounded(self):
        remote = await self.call(self.plan("remote-error", arguments={"customer_id": "404"}))
        self.assertEqual((remote["state"], remote["reason"], remote["transmission"]), ("remote_error", "tool_error", "complete"))
        slow = await self.call(self.plan("deadline", tool="slow", arguments={}))
        self.assertEqual((slow["state"], slow["reason"], slow["transmission"]), ("outcome_unknown", "deadline", "complete"))
        self.assertEqual(await self.call(self.plan("deadline", tool="slow", arguments={})), slow)
        large = await self.call(self.plan("large", tool="large_text", arguments={}))
        self.assertEqual(large["state"], "completed")
        self.assertTrue(large["result"]["truncated"])

    @covers({"id": "invariants:fcb37f34e27e", "description": "The current registry is checked again at every call: a server or tool removed or disabled since the projection fails closed."})
    async def test_registry_change_is_enforced_on_the_next_call(self):
        path = self.wrapper.work / "store" / "registry.json"
        registry = json.loads(path.read_text(encoding="utf-8"))
        registry["version"] = 8
        registry["servers"]["crm"]["enabled"] = False
        path.write_text(json.dumps(registry, separators=(",", ":")), encoding="utf-8")
        await asyncio.sleep(0.02)
        refused = await self.call(self.plan("disabled-now"))
        self.assertEqual((refused["state"], refused["reason"], refused["registry_version"]), ("refused", "policy_denied", 8))

    @covers(
        {"id": "invariants:12c6b1cc2307", "description": "Exactly two kinds of caller are admitted. origin agentic: the envelope must verify with the registry's Ed25519 public key under the domain BRIQUE-MCP-AUTHORITY-V1, be unexpired, and its claims must equal call_id, projection_id, tool and the sha256 of arguments_json. origin plan: the address the engine set as the origin of the call (context and capacity) must be listed in the registry's plans. Anything else is refused, whatever it claims."},
        {"id": "invariants:6640029b2219", "description": "If the tool's current fingerprint differs from the one in the projection, the call is refused as projection_stale and nothing is sent."},
    )
    async def test_agentic_envelope_binds_the_projection_tool_and_exact_arguments(self):
        projection = await self.wrapper.call(
            "/root/mcp/client/tools",
            {"servers": ["crm"], "mandatory": []},
            caller_context="/root/agentic",
            caller_capacity="pilot.activate",
        )
        tool = next(item["model_name"] for item in projection["tools"] if item["model_name"].endswith("customer_read"))
        arguments_json = '{"customer_id":"42"}'
        envelope = await self.signed_envelope("agentic-ok", projection["projection_id"], tool, arguments_json)
        result = await self.call({
            "call_id": "agentic-ok", "origin": "agentic", "envelope": envelope,
            "projection_id": projection["projection_id"], "tool": tool, "arguments_json": arguments_json,
        })
        self.assertEqual((result["state"], result["transmission"]), ("completed", "complete"))

        projection_path = self.wrapper.work / "store" / "projections" / f"{projection['projection_id']}.json"
        persisted = json.loads(projection_path.read_text(encoding="utf-8"))
        next(item for item in persisted["tools"] if item["model_name"] == tool)["fingerprint"] = "0" * 64
        projection_path.write_text(json.dumps(persisted, separators=(",", ":")), encoding="utf-8")
        stale_envelope = await self.signed_envelope("agentic-stale", projection["projection_id"], tool, arguments_json)
        stale = await self.call({
            "call_id": "agentic-stale", "origin": "agentic", "envelope": stale_envelope,
            "projection_id": projection["projection_id"], "tool": tool, "arguments_json": arguments_json,
        })
        self.assertEqual((stale["state"], stale["reason"], stale["transmission"]), ("refused", "projection_stale", "none"))

    @covers({"id": "invariants:fb2fd46a9ef9", "description": "A panic in the handler commits the most conservative state it can prove (outcome_unknown once transmitting was recorded) before answering."})
    async def test_panic_after_transmitting_is_committed_conservatively(self):
        response = await self.response(self.plan("panic-after-transmitting"))
        self.assertEqual(response["status"], "error")
        self.assertEqual((response["error"]["code"], response["error"]["details"]["reason"]), ("internal", "gateway_panic"))
        status = await self.wrapper.call(
            "/root/mcp/client/status",
            {"call_id": "panic-after-transmitting"},
            caller_context="/root/agentic",
            caller_capacity="pilot.activate",
        )
        self.assertEqual((status["known"], status["state"], status["reason"], status["transmission"]), (True, "outcome_unknown", "internal", "possible"))
