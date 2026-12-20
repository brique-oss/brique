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
journal_message = _support.journal_message


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class ContinuityStrandedContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/continuity/continuity.stranded"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        pilot_descriptor = {
            "objective": {"name": "pilot_default", "type": "pilot_definition"},
            "functional": {"format": "json", "schema_ref": "/root/agentic/pilot/schema/pilot_definition_data"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        framework_descriptor = {
            "objective": {"name": "pilot_framework", "type": "framework"},
            "functional": {"format": "text"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create("pilot_default", pilot_descriptor, {}, context="/root/agentic")
        await self.port.matter_create("pilot_framework", framework_descriptor, "FRAMEWORK TEXT", context="/root/agentic/prompt")
        revision = self.engine.next_revision()
        self.engine.structures[("/root/agentic", "continuities")] = {
            "functional": {"items": []}, "brique": {"revision": revision}, "revision": revision,
        }

    async def create(self, continuity_id):
        return await self.wrapper.call("/root/agentic/continuity/continuity.create", {
            "continuity_id": continuity_id,
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": {"goal": continuity_id},
        })

    async def seed_stranded_world(self):
        for continuity_id in ("dead_running", "dead_waiting", "pending_work", "interrupted", "open_group", "calm", "suspended", "archived"):
            await self.create(continuity_id)
        for continuity_id, status, run_id in (
            ("dead_running", "running", "R_DEAD"), ("dead_waiting", "waiting", "R_OLD"), ("suspended", "suspended", None),
        ):
            runtime = self.engine.matters[("/root/agentic", f"runtime_{continuity_id}")]["content"]
            runtime.update(status=status, run_id=run_id)
        pending = journal_message(2, "pending-1", content="work")
        self.engine.matters[("/root/agentic", "journal_pending_work")]["lines"].append(pending)
        self.engine.matters[("/root/agentic", "mailbox_pending_work")]["content"]["entries"] = [
            {"message_id": "pending-1", "priority": "normal", "status": "pending"},
        ]
        self.engine.matters[("/root/agentic", "runtime_interrupted")]["content"]["current_message_id"] = "interrupted-1"
        self.engine.matters[("/root/agentic", "runtime_open_group")]["content"]["active_wait_groups"] = [
            {"id": "g", "condition": "all", "status": "waiting", "expected": [], "received": []},
        ]
        self.engine.matters[("/root/agentic", "continuity_archived")]["content"]["status"] = "archived"
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)

    @covers(
        {"id": "morphing:82a43dbe1bd0", "description": "The continuities of the Structure become the identifiers of those that need a run, each with the reason."},
        {"id": "invariants:f490aed6dc19", "description": "Examining a continuity only reads its state: nothing is written."},
        {"id": "invariants:f17b8869909c", "description": "A continuity is stranded when its runtime says running or waiting for a run known to be absent in its owning wrapper; an uncertain liveness result from a different owner keeps the run considered alive."},
        {"id": "invariants:1ce9c391b243", "description": "A continuity is stranded when it is idle and holds a pending message that its journal holds, a current message or an active wait group."},
        {"id": "invariants:37e2e1324a85", "description": "An archived or suspended continuity, and an idle continuity with no work, is never stranded."},
        {"id": "invariants:0a9cdbccaff4", "description": "The continuities are taken from the canonical Structure continuities, in its order; when continuity_ids is given, only these are examined."},
        {"id": "success:40cf954d6443", "description": "continuity_ids lists the stranded continuities and reasons says why for each."},
    )
    async def test_stranded_detection_is_ordered_scoped_and_read_only(self):
        await self.seed_stranded_world()
        before = self.engine.snapshot()
        result = await self.call({})
        self.assertEqual(result["continuity_ids"], ["dead_running", "dead_waiting", "pending_work", "interrupted", "open_group"])
        self.assertEqual(result["examined"], 8)
        self.assertIn("not alive", result["reasons"]["dead_running"])
        self.assertNotIn("calm", result["continuity_ids"])
        self.assertNotIn("suspended", result["continuity_ids"])
        self.assertNotIn("archived", result["continuity_ids"])
        scoped = await self.call({"continuity_ids": ["open_group", "calm", "dead_running"]})
        self.assertEqual((scoped["continuity_ids"], scoped["examined"]), (["dead_running", "open_group"], 3))
        self.assertEqual(self.engine.snapshot(), before)

    @covers({"id": "invariants:f17b8869909c", "description": "A continuity is stranded when its runtime says running or waiting for a run known to be absent in its owning wrapper; an uncertain liveness result from a different owner keeps the run considered alive."})
    async def test_other_wrapper_liveness_protects_live_and_uncertain_runs(self):
        owner = "agentic_core_python" if self.wrapper.wrapper_name == "agentic_core_rust" else "agentic_core_rust"
        states = {"live": "running", "dead": "waiting", "busy": "running", "missing": "waiting"}
        for continuity_id, status in states.items():
            await self.create(continuity_id)
            runtime = self.engine.matters[("/root/agentic", f"runtime_{continuity_id}")]["content"]
            runtime.update(status=status, run_id=f"run_{continuity_id}@{owner}")

        async def liveness(_port, params):
            continuity_id = params["continuity_id"]
            self.assertEqual(params["run_id"], f"run_{continuity_id}@{owner}")
            if continuity_id == "busy":
                raise FakeEngineError("unavailable", "owner busy", {"reason": "busy"})
            if continuity_id == "missing":
                raise FakeEngineError("not_found", "owner absent", {"reason": "not_found"})
            return {"live": continuity_id == "live"}

        self.engine.substitute(f"/root/agentic/runtime/liveness.{owner}", liveness)
        before = self.engine.snapshot()
        result = await self.call({})
        self.assertEqual(result["continuity_ids"], ["dead", "missing"])
        self.assertEqual(result["examined"], len(states))
        self.assertEqual(self.engine.snapshot(), before)

    @covers({"id": "failure:a6709e4ebe81", "description": "Fails if the Structure of the continuities cannot be read."})
    async def test_missing_structure_is_a_consistency_failure(self):
        self.engine.structures.pop(("/root/agentic", "continuities"))
        answer = await self.response({})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "conflict"))

    @covers({"id": "failure:32de9ccc9181", "description": "A continuity whose Matters cannot be read is skipped and named in skipped; it does not stop the others."})
    async def test_unreadable_continuity_is_skipped_without_stopping_others(self):
        await self.seed_stranded_world()
        self.engine.matters.pop(("/root/agentic", "runtime_pending_work"))
        result = await self.call({})
        self.assertEqual([item["continuity_id"] for item in result["skipped"]], ["pending_work"])
        self.assertIn("open_group", result["continuity_ids"])
