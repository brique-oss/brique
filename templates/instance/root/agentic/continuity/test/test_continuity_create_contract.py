from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class AgenticCapacityContract(ConfiguredWrapperContract):
    """Exercise the realization selected by each Capacity descriptor."""

    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/continuity/continuity.create"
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
        {"id": "morphing:8662846c7bb6", "description": "A founding intention and pilot reference become a complete idle cognitive continuity with its mailbox, runtime, and optional explicit relations."},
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
        {"id": "invariants:0bf7aad2e80b", "description": "Every new continuity is automatically referenced by the canonical continuities Structure."},
        {"id": "invariants:3ea15ab045d3", "description": "Each created Matter descriptor carries functional.format json and functional.schema_ref to the data schema of its content (continuity_data, mailbox_data or runtime_data), with brique.substance_mode brique and brique.substance_type text; the content itself is the substance passed as the payload of matter.create, never a part of the descriptor. The wrapper validates every content it writes against that schema because the engine does not."},
        {"id": "invariants:ee122ad7acda", "description": "Each created Matter carries a tracked brique.revision, since every later write is guarded by expected_revision."},
        {"id": "invariants:9bf09a36bec2", "description": "A creation by succession carries predecessor_id, lineage_id and generation; a plain creation starts a new lineage: lineage_id is its own id and generation 1."},
        {"id": "success:d352df1c6871", "description": "continuity, mailbox, and runtime Matters are created with the same continuity identity."},
        {"id": "success:e508ce03bcbb", "description": "The new continuity is automatically referenced by the canonical continuities Structure."},
        {"id": "success:c52c754c4637", "description": "The result is ready to receive its first message through mailbox.send."},
    )
    async def test_creation_materializes_the_declared_initial_state(self):
        result = await self.create("alpha")
        self.assertEqual(result, {"continuity_id": "alpha", "created": True})
        continuity = self.content("continuity_alpha")
        mailbox = self.content("mailbox_alpha")
        runtime = self.content("runtime_alpha")
        journal = self.engine.matters[("/root/agentic", "journal_alpha")]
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
            [{"kind": "matter_ref", "context": "/root/agentic", "matter_id": "continuity_alpha", "role": "continuity"}],
        )
        for kind in ("continuity", "mailbox", "runtime"):
            matter = self.engine.matters[("/root/agentic", f"{kind}_alpha")]
            self.assertEqual(matter["descriptor"], {"format": "json", "schema_ref": f"/root/agentic/{kind}/schema/{kind}_data"})
            self.assertEqual(matter["brique"]["substance_mode"], "brique")
            self.assertIsInstance(matter["revision"], int)
        self.assertEqual(journal["descriptor"], {"format": "jsonl", "schema_ref": "/root/agentic/continuity/schema/message"})
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/agentic/runtime/pilot.activate", called)
        self.assertNotIn("/root/agentic/mailbox/mailbox.send", called)

    @covers(
        {"id": "invariants:40c9831be7a5", "description": "Each step treats an already realized step in its expected state as an idempotent success; a present but contradictory Matter or relation fails as a consistency failure; re-running the creation completes the remaining steps."},
        {"id": "failure:4d1893c049bc", "description": "Fails if continuity_id designates an existing continuity whose state contradicts the requested creation; an identical existing creation is an idempotent success."},
        {"id": "failure:a32c2cbaedf6", "description": "Fails with a consistency failure when an existing Matter or relation contradicts the expected state."},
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

    @covers({"id": "failure:1fb2a740c8ba", "description": "Fails when generation is not a positive integer."})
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

    @covers({"id": "failure:67202adf930c", "description": "Fails if parent_id is provided but the parent continuity does not exist."})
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
        {"id": "invariants:c07b081aac27", "description": "Parent and child relations are explicit and bidirectionally coherent when parent_id is provided."},
        {"id": "invariants:b71521a78bee", "description": "Structure placement is independent of parent-child cognitive relation."},
        {"id": "invariants:57daddbf5f3f", "description": "Mutations of the Matters of one continuity are serialized by short critical-section locks keyed by continuity_id inside the agentic_core wrapper process: a lock is held only around a read, recompute and guarded write, never during an LLM inference, an external invoke or a wait; it is never the sole guarantee."},
        {"id": "invariants:ce7d95e192ea", "description": "Every write to a mutable Matter carries expected_revision; a revision conflict causes a bounded read, recompute and retry."},
        {"id": "invariants:7fb44edc83d1", "description": "Revision is opaque concurrency metadata and is never used as an application sequence."},
        {"id": "invariants:9ea0151396a1", "description": "Each Matter mutation is individually atomic; the operation as a whole is a recoverable multi-Matter operation with no rollback, whose global consistency is reconstructed through deterministic, idempotent steps and optimistic concurrency."},
        {"id": "invariants:1a897b361fc6", "description": "Locks held simultaneously are acquired in deterministic continuity_id order; a lock of a parent continuity is never held around a recursive call on a child, the state being revalidated when the call returns."},
        {"id": "invariants:2ea94fc0bb63", "description": "Creation is a recoverable multi-step protocol executed in this order: journal Matter, continuity Matter (header, which references the journal), mailbox Matter, runtime Matter, parent relation, Structure relation."},
        {"id": "invariants:bc73f5e667ba", "description": "Writes to the parent Matter and to the canonical continuities Structure carry the same expected_revision guard, read just before the write."},
        {"id": "success:10298449ae16", "description": "If parent_id is provided, the child stores parent_id and the parent stores the child id."},
    )
    async def test_parent_and_structure_relations_are_guarded_and_ordered(self):
        await self.create("parent")
        self.engine.observations.clear()
        await self.create("child", parent_id="parent")
        self.assertEqual(self.content("continuity_child")["parent_id"], "parent")
        self.assertEqual(self.content("continuity_parent")["children"], ["child"])
        items = self.engine.structures[("/root/agentic", "continuities")]["functional"]["items"]
        self.assertEqual({item["matter_id"] for item in items}, {"continuity_parent", "continuity_child"})
        mutations = [
            (item["kind"], item["target"])
            for item in self.engine.observations
            if item.get("kind") in {"matter_create", "matter_append", "matter_write", "structure_patch"}
        ]
        self.assertEqual(mutations, [
            ("matter_create", "/root/agentic/journal_child"),
            ("matter_create", "/root/agentic/continuity_child"),
            ("matter_create", "/root/agentic/mailbox_child"),
            ("matter_create", "/root/agentic/runtime_child"),
            ("matter_append", "/root/agentic/journal_child"),
            ("matter_write", "/root/agentic/continuity_parent"),
            ("structure_patch", "/root/agentic/continuities"),
        ])
        parent_write = next(item for item in self.engine.observations if item.get("kind") == "matter_write")
        structure_patch = next(item for item in self.engine.observations if item.get("kind") == "structure_patch")
        self.assertIsNotNone(parent_write["expected_revision"])
        self.assertIsNotNone(structure_patch["expected_revision"])

    @covers(
        {"id": "invariants:dd3e14b99c9a", "description": "Creation does not invoke pilot.activate."},
        {"id": "failure:10238a4c9d8a", "description": "Fails if one of the required Matter creations cannot be completed coherently."},
        {"id": "failure:f13f022246da", "description": "Does not start cognition after partial creation."},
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
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/agentic/runtime/pilot.activate", called)
        self.assertTrue((await self.create("broken"))["created"])

    @covers({"id": "failure:78ab170f1354", "description": "A failed parent or structure relation must not be silently ignored when that relation was explicitly requested."})
    async def test_structure_relation_failure_is_not_swallowed(self):
        from capacity_validation.fake_engine import FakeEngineError

        self.engine.inject(
            "structure.patch", "/root/agentic/continuities",
            FakeEngineError("unavailable", "injected structure failure"),
        )
        answer = await self.response({
            "continuity_id": "orphaned",
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "goal",
        })
        self.assertEqual(answer["status"], "error")
        self.assertEqual(answer["error"]["code"], "unavailable")

    @covers(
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

    @covers({"id": "failure:561e7823db81", "description": "Fails if initial_intention is missing."})
    async def test_initial_intention_is_required_before_any_mutation(self):
        before = self.engine.snapshot()
        answer = await self.response({
            "continuity_id": "missing_intention",
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
        })
        self.assertEqual(answer["status"], "error")
        self.assertEqual(answer["error"]["code"], "invalid")
        self.assertEqual(self.engine.snapshot(), before)

    @covers({"id": "failure:e3ac89884159", "description": "Fails explicitly with a concurrency failure when the bounded retries on revision conflict are exhausted."})
    async def test_exhausted_revision_conflicts_fail_explicitly(self):
        from capacity_validation.fake_engine import FakeEngineError

        self.engine.inject(
            "structure.patch", "/root/agentic/continuities",
            FakeEngineError("refused", "injected revision mismatch", {"reason": "revision_mismatch"}),
            times=12,
        )
        answer = await self.response({
            "continuity_id": "conflicted",
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "goal",
        })
        self.assertEqual(answer["status"], "error")
        self.assertEqual(answer["error"]["code"], "conflict")
        self.assertEqual(answer["error"]["details"]["reason"], "concurrency_failure")


class ContinuityCreateMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/continuity/continuity.create'
    MATTER_CONTEXT = "/root/agentic"

    @covers({"id": "failure:f5e7603876f0", "description": "Fails if pilot_ref is missing or invalid."}, capacity="/root/agentic/continuity/continuity.create")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))
