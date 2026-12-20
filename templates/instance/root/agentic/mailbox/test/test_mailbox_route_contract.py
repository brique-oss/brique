from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError

import importlib.util

_support_path = Path(__file__).resolve().parents[2] / "test" / "_agentic_contract_support.py"
_support_spec = importlib.util.spec_from_file_location("_agentic_contract_support", _support_path)
_support = importlib.util.module_from_spec(_support_spec)
_support_spec.loader.exec_module(_support)
configure_experiment = _support.configure_experiment
journal_message = _support.journal_message


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class MailboxRouteContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/mailbox/mailbox.route"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        await configure_experiment(self)
        self.activations = []

    def bind_dependencies(self):
        async def activate(_port, params):
            self.activations.append({"params": params, "snapshot": self.engine.snapshot()})
            return {}

        async def delete(_port, params):
            return await self.wrapper.call("/root/agentic/continuity/continuity.delete", params)

        self.engine.substitute("/root/agentic/runtime/pilot.activate", activate)
        self.engine.substitute("/root/agentic/continuity/continuity.delete", delete)

    async def seed_continuity(self, continuity_id="c1", **create_overrides):
        self.bind_dependencies()
        params = {
            "continuity_id": continuity_id,
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "goal",
        }
        params.update(create_overrides)
        await self.wrapper.call("/root/agentic/continuity/continuity.create", params)

    @staticmethod
    def message(identifier="n1", kind="user", content="hello", **extra):
        value = {"id": identifier, "from": "user:1", "kind": kind, "content": content}
        value.update(extra)
        return value

    async def route(self, message_id="n1"):
        return await self.call({"continuity_id": "c1", "message_id": message_id})

    async def seed_accepted(self, identifier="n1", kind="user", content="hello", priority="normal", correlation=None):
        await self.seed_continuity()
        message = journal_message(2, identifier, kind, content)
        message["correlation"] = correlation or {}
        self.engine.matters[("/root/agentic", "journal_c1")]["lines"].append(message)
        self.content("mailbox")["entries"].append({"message_id": identifier, "priority": priority, "status": "pending"})
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        self.bind_dependencies()

    async def wait_activation(self, count=1):
        for _ in range(200):
            if len(self.activations) >= count:
                return
            await asyncio.sleep(0.01)
        self.fail("pilot.activate was not requested")

    async def wait_journal_event(self, event):
        for _ in range(300):
            lines = self.engine.matters.get(("/root/agentic", "journal_c1"), {}).get("lines", [])
            found = [line for line in lines if line.get("kind") == "error" and line.get("content", {}).get("event") == event]
            if found:
                return found
            await asyncio.sleep(0.01)
        self.fail(f"journal event {event} was not written")

    async def wait_mailbox_ids(self, expected, continuity_id="c1"):
        wanted = set(expected)
        for _ in range(300):
            entries = self.content("mailbox", continuity_id)["entries"]
            if wanted.issubset({entry["message_id"] for entry in entries}):
                return entries
            await asyncio.sleep(0.01)
        self.fail(f"mailbox entries {sorted(wanted)} were not reserved")

    def content(self, matter_id, continuity_id="c1"):
        return self.engine.matters[("/root/agentic", f"{matter_id}_{continuity_id}")]["content"]

    @covers(
        {"id": "morphing:d0b9026dda8e", "description": "A persisted mailbox event becomes an expected-result capture, a control transition, or pending normal work."},
        {"id": "invariants:0756f1cdfe90", "description": "Only one routing branch applies to one newly accepted message."},
        {"id": "invariants:371f5c946194", "description": "An idempotent retry does not append, enqueue or capture twice; it may repeat the idempotent pilot.activate wake request to repair a crash or an unknown wake outcome after the durable commit."},
        {"id": "invariants:4ee63c5e0da9", "description": "pilot.activate is invoked only after persistence is coherent."},
        {"id": "invariants:049253f4fc78", "description": "Activation through pilot.activate is non-blocking (await_response false): mailbox.route never waits for a cognitive run."},
        {"id": "invariants:fc027a0f10db", "description": "The stored message and reserved priority are read from the continuity Matters; neither can be supplied by the caller."},
    )
    async def test_normal_routing_reads_only_durable_message_and_wakes(self):
        await self.seed_accepted()
        result = await self.call({"continuity_id": "c1", "message_id": "n1", "message": {"kind": "control"}, "priority": "control"})
        self.assertEqual((result["message_id"], result["priority"], result["status"], result["wake"]), ("n1", "normal", "pending", True))
        await self.wait_activation()
        self.assertEqual(self.activations[0]["params"], {"continuity_id": "c1", "wake": True})
        before = self.engine.snapshot()
        await self.route()
        self.assertEqual(self.engine.snapshot(), before)
        self.assertEqual(len(self.content("mailbox")["entries"]), 1)

    @covers(
        {"id": "invariants:d52943fba7d9", "description": "One incoming message can satisfy at most one active wait group."},
        {"id": "invariants:496f31cd434d", "description": "Expected is contextual and exists only when an active wait group actually matches."},
    )
    async def test_expected_response_is_captured_once(self):
        await self.seed_accepted("r1", "capacity_response", {"response": {"status": "ok"}}, "expected", {"intention_id": "i1"})
        self.content("runtime").update(status="waiting", run_id="R1", current_message_id="m0", active_wait_groups=[{
            "id": "g1", "condition": "all", "status": "waiting", "received": [],
            "expected": [{"type": "intention", "ref": "i1", "correlation": {"intention_id": "i1"}}],
        }])
        result = await self.route("r1")
        self.assertEqual((result["priority"], result["status"], result["wait_group_id"], result["claimed_by"]), ("expected", "claimed", "g1", "R1"))
        await self.route("r1")
        self.assertEqual(self.content("runtime")["active_wait_groups"][0]["received"], [{"expected_ref": "i1", "message_id": "r1", "outcome": "success"}])

    @covers(
        {"id": "failure:fbfab5f3f447", "description": "A message without a durable journal line and an active mailbox entry is refused before any routing effect."},
        {"id": "failure:e0c8a2c44187", "description": "An invalid or inconsistent stored priority is refused."},
    )
    async def test_uncommitted_and_inconsistent_entries_are_refused(self):
        await self.seed_accepted()
        before = self.engine.snapshot()
        result = await self.response({"continuity_id": "c1", "message_id": "missing"})
        self.assertEqual((result["status"], result["error"]["code"]), ("error", "refused"))
        self.assertEqual(self.engine.snapshot(), before)
        self.content("mailbox")["entries"][0]["priority"] = "control"
        before = self.engine.snapshot()
        result = await self.response({"continuity_id": "c1", "message_id": "n1"})
        self.assertEqual((result["status"], result["error"]["code"]), ("error", "invalid"))
        self.assertEqual(self.engine.snapshot(), before)
        self.content("mailbox")["entries"].clear()
        before = self.engine.snapshot()
        result = await self.response({"continuity_id": "c1", "message_id": "n1"})
        self.assertEqual((result["status"], result["error"]["code"]), ("error", "refused"))
        self.assertEqual(self.engine.snapshot(), before)

    @covers(
        {"id": "invariants:04ec78d801f7", "description": "A wake that is refused because the callee is busy is asked again, a bounded number of times; if it is still refused, the refusal is written in the journal of the continuity as a wake_refused error line, never lost in silence."},
    )
    async def test_persistent_busy_wake_is_retried_then_recorded(self):
        await self.seed_accepted("busy-wake")
        previous = {name: os.environ.get(name) for name in ("BRIQUE_AGENTIC_WAKE_ATTEMPTS", "BRIQUE_BUSY_BASE_MS", "BRIQUE_BUSY_CAP_MS")}
        os.environ.update(BRIQUE_AGENTIC_WAKE_ATTEMPTS="2", BRIQUE_BUSY_BASE_MS="0", BRIQUE_BUSY_CAP_MS="0")
        try:
            await self.engine.stop_wrapper(self.wrapper)
            self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
            calls = []

            async def busy(_port, params):
                calls.append(params)
                raise FakeEngineError("refused", "busy", {"reason": "busy"})

            self.engine.substitute("/root/agentic/runtime/pilot.activate", busy)
            await self.route("busy-wake")
            lines = await self.wait_journal_event("wake_refused")
            self.assertEqual((lines[0]["content"]["reason"], lines[0]["content"]["attempts"]), ("busy", 2))
            self.assertEqual(len(calls), 2)
            self.assertEqual(self.content("mailbox")["entries"][0]["status"], "pending")
        finally:
            for name, value in previous.items():
                if value is None:
                    os.environ.pop(name, None)
                else:
                    os.environ[name] = value


    @covers(
        {"id": "invariants:db5599e9f293", "description": "A wake transport failure is reconciled with durable state and, if work is still idle and pending, is written as a wake_failed error with outcome unknown; it is never replayed blindly."},
    )
    async def test_unknown_wake_failure_is_reconciled_and_recorded(self):
        await self.seed_accepted("lost-wake")
        calls = []

        async def unavailable(_port, params):
            calls.append(params)
            raise FakeEngineError("unavailable", "transport failed", {"reason": "transport_error", "outcome": "unknown"})

        self.engine.substitute("/root/agentic/runtime/pilot.activate", unavailable)
        await self.route("lost-wake")
        lines = await self.wait_journal_event("wake_failed")
        self.assertEqual((lines[0]["content"]["reason"], lines[0]["content"]["outcome"]), ("transport_error", "unknown"))
        self.assertEqual(len(calls), 1)
