from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class ContinuityMaterializeContract(ConfiguredWrapperContract):
    """Exercise the realization selected by each Capacity descriptor."""

    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/continuity/continuity.materialize"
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

    async def create(self, continuity_id="c1", **overrides):
        params = {
            "continuity_id": continuity_id,
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": {"goal": "ship"},
        }
        params.update(overrides)
        return await self.call(params)

    def content(self, matter_id):
        return self.engine.matters[("/root/agentic", matter_id)]["content"]

    @covers(
        {"id": "morphing:20b40f368457", "description": "A founding intention and pilot reference become the recoverable owned Matter bundle of an idle continuity."},
        {"id": "invariants:0339aa508925", "description": "A valid continuity always has exactly one associated mailbox."},
        {"id": "invariants:9002fc66524c", "description": "A valid continuity always has exactly one associated runtime."},
        {"id": "invariants:ebbb72665884", "description": "initial_intention is present at creation."},
        {"id": "invariants:92643d2da812", "description": "current_intention initially equals initial_intention, unless a succession carries the current_intention of its predecessor."},
        {"id": "invariants:9f51efd4b50d", "description": "pilot_ref is present at creation."},
        {"id": "invariants:63f89410c903", "description": "The journal initially holds only the cognitive frame line."},
        {"id": "invariants:a7b8f5d3caef", "description": "The first line of the journal is the cognitive frame, copied from its Matter at creation (kind framework); a missing or empty frame refuses the creation before any effect."},
        {"id": "invariants:34dac6405eb1", "description": "runtime initially has status idle."},
        {"id": "invariants:0779f13ae3d4", "description": "runtime initially has no run_id."},
        {"id": "invariants:a45e14ebb4da", "description": "runtime initially has no current_message_id."},
        {"id": "invariants:281e59e93a59", "description": "runtime initially has no active wait groups."},
        {"id": "invariants:0212412b9d9f", "description": "mailbox initially has no entries."},
        {"id": "invariants:185bdf00c817", "description": "Creation does not send the first mailbox message."},
        {"id": "invariants:237edf9e1e15", "description": "The Matter IDs of a continuity are derived deterministically from its continuity_id as continuity_<id> (header), journal_<id>, mailbox_<id>, and runtime_<id>."},
        {"id": "invariants:3ea15ab045d3", "description": "Each created Matter descriptor carries functional.format json and functional.schema_ref to the data schema of its content (continuity_data, mailbox_data or runtime_data), with brique.substance_mode brique and brique.substance_type text; the content itself is the substance passed as the payload of matter.create, never a part of the descriptor. The wrapper validates every content it writes against that schema because the engine does not."},
        {"id": "invariants:ee122ad7acda", "description": "Each created Matter carries a tracked brique.revision, since every later write is guarded by expected_revision."},
        {"id": "invariants:9bf09a36bec2", "description": "A creation by succession carries predecessor_id, lineage_id and generation; a plain creation starts a new lineage: lineage_id is its own id and generation 1."},
        {"id": "success:d352df1c6871", "description": "continuity, mailbox, and runtime Matters are created with the same continuity identity."},
        {"id": "invariants:4f6a55714a64", "description": "The journal is created before the continuity header, which references it."},
        {"id": "invariants:7a235f1c0e73", "description": "Parent and Structure relations are established by continuity.create after this transformation."},
    )
    async def test_creation_materializes_the_declared_initial_state(self):
        result = await self.create("alpha")
        self.assertEqual(result, {"continuity_id": "alpha", "parent_id": None, "created": True})
        continuity = self.content("continuity_alpha")
        mailbox = self.content("mailbox_alpha")
        runtime = self.content("runtime_alpha")
        journal = self.engine.matters[("/root/agentic", "journal_alpha")]
        self.assertEqual(continuity["id"], "alpha")
        self.assertEqual(continuity["children"], [])
        self.assertEqual(continuity["initial_intention"], {"goal": "ship"})
        self.assertEqual(continuity["current_intention"], continuity["initial_intention"])
        self.assertEqual(continuity["pilot_ref"], {"context": "/root/agentic", "matter_id": "pilot_default"})
        self.assertEqual((continuity["lineage_id"], continuity["generation"]), ("alpha", 1))
        self.assertEqual(mailbox, {"continuity_id": "alpha", "entries": []})
        self.assertEqual(runtime, {"continuity_id": "alpha", "status": "idle", "run_id": None, "current_message_id": None, "active_wait_groups": []})
        self.assertEqual(len(journal["lines"]), 1)
        self.assertEqual(journal["lines"][0]["kind"], "framework")
        self.assertEqual(journal["lines"][0]["content"], {"text": "FRAMEWORK TEXT", "source": "/root/agentic/prompt/pilot_framework"})
        self.assertEqual(
            self.engine.structures[("/root/agentic", "continuities")]["functional"]["items"],
            [],
        )
        for kind in ("continuity", "mailbox", "runtime"):
            matter = self.engine.matters[("/root/agentic", f"{kind}_alpha")]
            self.assertEqual(matter["descriptor"], {"format": "json", "schema_ref": f"/root/agentic/{kind}/schema/{kind}_data"})
            self.assertEqual(matter["brique"]["substance_mode"], "brique")
            self.assertIsInstance(matter["revision"], int)
        self.assertEqual(journal["descriptor"], {"format": "jsonl", "schema_ref": "/root/agentic/continuity/schema/message"})
        created = [item["target"] for item in self.engine.observations if item.get("kind") == "matter_create"]
        self.assertLess(created.index("/root/agentic/journal_alpha"), created.index("/root/agentic/continuity_alpha"))
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/agentic/runtime/pilot.activate", called)
        self.assertNotIn("/root/agentic/mailbox/mailbox.send", called)


    @covers(
        {"id": "invariants:40c9831be7a5", "description": "Each step treats an already realized step in its expected state as an idempotent success; a present but contradictory Matter or relation fails as a consistency failure; re-running the creation completes the remaining steps."},
        {"id": "failure:4d1893c049bc", "description": "Fails if continuity_id designates an existing continuity whose state contradicts the requested creation; an identical existing creation is an idempotent success."},
    )
    async def test_creation_is_idempotent_and_rejects_a_contradictory_state(self):
        self.assertTrue((await self.create())["created"])
        self.assertFalse((await self.create())["created"])
        answer = await self.response({
            "continuity_id": "c1",
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "another",
        })
        self.assertEqual(answer["status"], "error")
        self.assertEqual(answer["error"]["code"], "conflict")


    @covers(
        {"id": "failure:1fb2a740c8ba", "description": "Fails when generation is not a positive integer."},
    )
    async def test_generation_must_be_a_positive_integer(self):
        for generation in (0, -1, "2", True, 1.5):
            with self.subTest(generation=generation):
                answer = await self.response({
                    "continuity_id": "bad_generation",
                    "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
                    "initial_intention": "goal",
                    "generation": generation,
                })
                self.assertEqual(answer["status"], "error")
                self.assertEqual(answer["error"]["code"], "invalid")


    @covers(
        {"id": "failure:67202adf930c", "description": "Fails if parent_id is provided but the parent continuity does not exist."},
    )
    async def test_unknown_parent_fails_before_any_mutation(self):
        before = self.engine.snapshot()
        answer = await self.response({
            "continuity_id": "child",
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "goal",
            "parent_id": "ghost",
        })
        self.assertEqual(answer["status"], "error")
        self.assertEqual(answer["error"]["code"], "not_found")
        self.assertEqual(self.engine.snapshot(), before)


    @covers(
        {"id": "invariants:dd3e14b99c9a", "description": "Creation does not invoke pilot.activate."},
        {"id": "failure:10238a4c9d8a", "description": "Fails if one of the required Matter creations cannot be completed coherently."},
        {"id": "failure:f13f022246da", "description": "Does not start cognition after partial creation."},
        {"id": "failure:52b742ee5df2", "description": "If a later creation fails after an earlier one succeeded, the earlier Matters remain and re-running the creation completes the missing steps idempotently; no atomic rollback is pretended."},
    )
    async def test_partial_creation_fails_explicitly_without_starting_cognition(self):
        from capacity_validation.fake_engine import FakeEngineError

        self.engine.inject(
            "matter.create", "/root/agentic/mailbox_broken",
            FakeEngineError("unavailable", "injected mailbox creation failure"),
        )
        answer = await self.response({
            "continuity_id": "broken",
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": {"goal": "ship"},
        })
        self.assertEqual(answer["status"], "error")
        self.assertNotIn(("/root/agentic", "runtime_broken"), self.engine.matters)
        self.assertIn(("/root/agentic", "continuity_broken"), self.engine.matters)
        self.assertIn(("/root/agentic", "journal_broken"), self.engine.matters)
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/agentic/runtime/pilot.activate", called)
        self.assertTrue((await self.create("broken"))["created"])


    @covers(
        {"id": "failure:f5e7603876f0", "description": "Fails if pilot_ref is missing or invalid."},
        {"id": "invariants:cdb245096789", "description": "pilot_ref designates exactly one of a pilot_definition Matter { context, matter_id } and a Capacity { context, capacity, limits? }; the Matter or the Capacity must exist, in the context that pilot_ref names (a pilot_definition may live in any context)."},
        {"id": "invariants:4a97e717fe23", "description": "A pilot_ref designates a pilot, not any element that exists: a Matter must be a pilot_definition (its objective.type), a Capacity must declare itself a pilot (objective.agentic.pilot in its descriptor). An ordinary capacity is used by invoking it, never by launching it as a pilot; the refusal says what is missing."},
        {"id": "failure:adbf951ed745", "description": "Fails when pilot_ref designates both or neither of a Matter and a Capacity, or an unknown Matter or Capacity."},
        {"id": "failure:4e283de76d10", "description": "Fails with an invalid request when pilot_ref designates a Matter that is not a pilot_definition or a Capacity that does not declare itself a pilot, before anything is written."},
    )
    async def test_pilot_reference_must_designate_one_existing_pilot(self):
        descriptor = {
            "objective": {"name": "ordinary", "type": "dataset"},
            "functional": {"format": "json"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create("ordinary", descriptor, {}, context="/root/agentic")
        bad_refs = (
            None,
            {"context": "/root/agentic"},
            {"context": "/root/agentic", "matter_id": "pilot_default", "capacity": "tool"},
            {"context": "/root/agentic", "matter_id": "missing"},
            {"context": "/root/agentic", "matter_id": "ordinary"},
        )
        for index, pilot_ref in enumerate(bad_refs):
            with self.subTest(pilot_ref=pilot_ref):
                before = self.engine.snapshot()
                answer = await self.response({"continuity_id": f"bad_pilot_{index}", "pilot_ref": pilot_ref, "initial_intention": "goal"})
                self.assertEqual(answer["status"], "error")
                self.assertEqual(answer["error"]["code"], "invalid")
                self.assertEqual(self.engine.snapshot(), before)


    @covers(
        {"id": "failure:561e7823db81", "description": "Fails if initial_intention is missing."},
    )
    async def test_initial_intention_is_required_before_any_mutation(self):
        before = self.engine.snapshot()
        answer = await self.response({
            "continuity_id": "missing_intention",
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
        })
        self.assertEqual(answer["status"], "error")
        self.assertEqual(answer["error"]["code"], "invalid")
        self.assertEqual(self.engine.snapshot(), before)


    @covers({"id": "invariants:9bf09a36bec2", "description": "A creation by succession carries predecessor_id, lineage_id and generation; a plain creation starts a new lineage: lineage_id is its own id and generation 1."})
    async def test_succession_fields_are_carried(self):
        await self.create("alpha")
        await self.create("beta", predecessor_id="alpha", lineage_id="alpha", generation=2, current_intention="new goal")
        continuity = self.content("continuity_beta")
        self.assertEqual((continuity["predecessor_id"], continuity["lineage_id"], continuity["generation"], continuity["current_intention"]), ("alpha", "alpha", 2, "new goal"))

    @covers({"id": "invariants:a7b8f5d3caef", "description": "The first line of the journal is the cognitive frame, copied from its Matter at creation (kind framework); a missing or empty frame refuses the creation before any effect."})
    async def test_missing_frame_refuses_before_mutation(self):
        self.engine.matters.pop(("/root/agentic/prompt", "pilot_framework"))
        before = self.engine.snapshot()
        result = await self.response({"continuity_id": "c1", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"}, "initial_intention": "goal"})
        self.assertEqual(result["status"], "error")
        self.assertEqual(self.engine.snapshot(), before)
