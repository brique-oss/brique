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


class ContinuitySucceedMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/continuity/continuity.succeed'
    MATTER_CONTEXT = "/root/agentic"

    @covers({"id": "failure:bba4771fad43", "description": "Fails when summary is absent or empty."}, capacity="/root/agentic/continuity/continuity.succeed")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class ContinuitySucceedContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/continuity/continuity.succeed"
    MATTER_CONTEXT = "/root/agentic"
    SUMMARY = "Summary of what happened so far."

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

    def bind_nested(self):
        for reference in ("/root/agentic/continuity/continuity.create", "/root/agentic/mailbox/mailbox.send"):
            async def invoke(_port, params, ref=reference):
                return await self.wrapper.call(ref, params)
            self.engine.substitute(reference, invoke)

    async def create(self, continuity_id, **overrides):
        params = {
            "continuity_id": continuity_id,
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "goal",
        }
        params.update(overrides)
        return await self.wrapper.call("/root/agentic/continuity/continuity.create", params)

    async def seed_source(self):
        self.bind_nested()
        await self.create("p")
        await self.create("c1", parent_id="p")
        control = journal_message(
            2, "control-1", "control", {"action": "set_intention", "intention": "goal-2"}, sender="user:1",
        )
        self.engine.matters[("/root/agentic", "journal_c1")]["lines"].append(control)
        self.engine.matters[("/root/agentic", "mailbox_c1")]["content"]["entries"] = [
            {"message_id": "control-1", "priority": "control", "status": "pending"},
        ]
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        self.bind_nested()

    def content(self, matter_id):
        return self.engine.matters[("/root/agentic", matter_id)]["content"]

    @covers(
        {"id": "morphing:c2079e1188ae", "description": "A continuity and a summary become an archived continuity and its active successor."},
        {"id": "invariants:025845cb4d49", "description": "The successor identifier derives from the lineage: <lineage_id>_g<generation + 1>."},
        {"id": "invariants:2a95991ef7ee", "description": "The successor opens with its own cognitive frame (written by continuity.create); the summary is the first message after it and is never a stimulus."},
        {"id": "invariants:10f66ccdd73b", "description": "successor_id is written on the source before any pending message is transferred, so no message can be stranded in the source."},
        {"id": "invariants:07f16d7826bf", "description": "Pending messages are transferred in seq order with their identifiers preserved, then consumed at the source."},
        {"id": "invariants:e7c51b15e520", "description": "The archive status is the last write and the commit point; the journal of the source is never modified."},
        {"id": "invariants:9e81a97ea778", "description": "Every write of a document Matter is guarded by expected_revision and every journal append by expected_line_count, and critical sections are short locks by continuity_id never held across continuity.create."},
        {"id": "invariants:99c5429fca0b", "description": "A lineage has exactly one active continuity once the operation completes."},
        {"id": "success:43eb68ab7338", "description": "The response carries the source identifier, the successor identifier, archived true and the identifiers of the transferred messages."},
    )
    async def test_successor_is_created_framed_linked_and_committed_last(self):
        await self.seed_source()
        source_journal = list(self.engine.matters[("/root/agentic", "journal_c1")]["lines"])
        self.engine.observations.clear()
        result = await self.call({"continuity_id": "c1", "summary": self.SUMMARY})
        self.assertEqual(result, {"continuity_id": "c1", "successor_id": "c1_g2", "archived": True, "transferred": ["control-1"]})
        source, successor = self.content("continuity_c1"), self.content("continuity_c1_g2")
        self.assertEqual((source["status"], source["successor_id"]), ("archived", "c1_g2"))
        self.assertEqual((successor["status"], successor["predecessor_id"], successor["lineage_id"], successor["generation"]), ("active", "c1", "c1", 2))
        self.assertEqual(successor["current_intention"], "goal-2")
        lines = self.engine.matters[("/root/agentic", "journal_c1_g2")]["lines"]
        self.assertEqual([(line["kind"], line["id"]) for line in lines], [("framework", "framework_c1_g2"), ("summary", "summary_c1_g2"), ("control", "control-1")])
        self.assertEqual(lines[1]["content"], self.SUMMARY)
        self.assertEqual(self.engine.matters[("/root/agentic", "journal_c1")]["lines"], source_journal)
        self.assertEqual(self.content("mailbox_c1")["entries"], [])
        self.assertEqual(self.content("continuity_p")["children"], ["c1_g2"])
        guarded = [item for item in self.engine.observations if item.get("kind") in {"matter_write", "matter_append", "structure_patch"}]
        self.assertTrue(all(item.get("expected_revision") is not None or item.get("expected_line_count") is not None for item in guarded))
        source_writes = [index for index, item in enumerate(self.engine.observations) if item.get("kind") == "matter_write" and item.get("target") == "/root/agentic/continuity_c1"]
        self.assertTrue(source_writes)
        last_mutation = max(index for index, item in enumerate(self.engine.observations) if item.get("kind") in {"matter_write", "matter_append", "structure_patch", "matter_create"})
        self.assertEqual(source_writes[-1], last_mutation)

    @covers(
        {"id": "invariants:543e18b56819", "description": "A continuity with an active wait group cannot succeed."},
        {"id": "invariants:d9b49a038a50", "description": "Only an idle continuity, or the run that owns it, can succeed."},
        {"id": "failure:bba4771fad43", "description": "Fails when summary is absent or empty."},
        {"id": "failure:13847d10df30", "description": "Fails when the continuity does not exist."},
        {"id": "failure:7d9e2a606cd4", "description": "Fails when the continuity has an active wait group."},
        {"id": "failure:227b6660cfd1", "description": "Fails when the continuity is not idle and no run_id is given, or when run_id is not its owner."},
    )
    async def test_preconditions_refuse_without_mutation(self):
        await self.seed_source()
        for summary in (None, "", "  ", {}):
            answer = await self.response({"continuity_id": "c1", "summary": summary})
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "invalid"))
        self.assertEqual((await self.response({"continuity_id": "ghost", "summary": self.SUMMARY}))["error"]["code"], "not_found")
        runtime = self.content("runtime_c1")
        runtime.update(status="waiting", run_id="R1", active_wait_groups=[{"id": "g", "condition": "all", "status": "waiting", "expected": [], "received": []}])
        self.assertEqual((await self.response({"continuity_id": "c1", "summary": self.SUMMARY, "run_id": "R1"}))["error"]["code"], "refused")
        runtime.update(status="running", run_id="R1", active_wait_groups=[])
        self.assertEqual((await self.response({"continuity_id": "c1", "summary": self.SUMMARY}))["error"]["code"], "refused")
        self.assertEqual((await self.response({"continuity_id": "c1", "summary": self.SUMMARY, "run_id": "R2"}))["error"]["code"], "refused")

    @covers(
        {"id": "invariants:58617628ea53", "description": "The operation is a recoverable multi-Matter operation: every step is idempotent and relaunching it completes the missing steps; no rollback is promised."},
        {"id": "failure:e3ac89884159", "description": "Fails explicitly with a concurrency failure when the bounded retries on revision conflict are exhausted."},
    )
    async def test_recovery_consistency_and_conflict_paths_are_explicit(self):
        await self.seed_source()
        self.engine.inject("matter.write", "/root/agentic/mailbox_c1", FakeEngineError("unavailable", "injected transfer failure"))
        self.assertEqual((await self.response({"continuity_id": "c1", "summary": self.SUMMARY}))["status"], "error")
        completed = await self.call({"continuity_id": "c1", "summary": self.SUMMARY})
        self.assertTrue(completed["archived"])
        self.assertEqual((await self.call({"continuity_id": "c1", "summary": self.SUMMARY}))["successor_id"], "c1_g2")

        await self.create("other")
        self.engine.inject(
            "matter.write", "/root/agentic/continuity_other",
            FakeEngineError("refused", "injected revision mismatch", {"reason": "revision_mismatch"}), times=12,
        )
        conflict = await self.response({"continuity_id": "other", "summary": self.SUMMARY})
        self.assertEqual((conflict["status"], conflict["error"]["code"]), ("error", "conflict"))

    @covers({"id": "failure:3b929546d3e6", "description": "Fails with a consistency failure when an existing continuity contradicts the planned successor or the source names another successor."})
    async def test_contradictory_existing_successor_is_rejected(self):
        await self.seed_source()
        await self.create("c1_g2", initial_intention="another intention")
        answer = await self.response({"continuity_id": "c1", "summary": self.SUMMARY})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "conflict"))
