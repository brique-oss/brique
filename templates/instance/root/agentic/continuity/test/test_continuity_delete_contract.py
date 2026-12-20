from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class ContinuityDeleteContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/continuity/continuity.delete"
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

    async def create(self, continuity_id, **overrides):
        params = {
            "continuity_id": continuity_id,
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": {"goal": continuity_id},
        }
        params.update(overrides)
        return await self.wrapper.call("/root/agentic/continuity/continuity.create", params)

    async def seed_tree(self):
        await self.create("p")
        await self.create("k", parent_id="p")
        await self.create("g", parent_id="k")
        await self.create("s", parent_id="p")
        await self.create("u")
        self.engine.matters[("/root/agentic", "journal_u")]["lines"].append({
            "id": "from-k", "seq": 2, "from": "continuity:k", "to": "continuity:u",
            "kind": "user", "content": "hello from k", "created_at": "2026-01-01T00:00:00Z", "correlation": {},
        })

    def content(self, matter_id):
        return self.engine.matters[("/root/agentic", matter_id)]["content"]

    def gone(self, continuity_id):
        return all(("/root/agentic", f"{kind}_{continuity_id}") not in self.engine.matters for kind in ("continuity", "journal", "mailbox", "runtime"))

    def structure_ids(self):
        items = self.engine.structures[("/root/agentic", "continuities")]["functional"]["items"]
        return sorted(item["matter_id"] for item in items)

    @covers({"id": "invariants:7cc0130629a0", "description": "Once invoked, continuity.delete performs the deletion immediately irrespective of runtime.status. Safe-point scheduling belongs to mailbox.send and pilot.activate."})
    async def test_direct_deletion_does_not_schedule_a_safe_point(self):
        for status in ("idle", "suspended", "running", "waiting"):
            with self.subTest(status=status):
                continuity_id = f"delete_{status}"
                await self.create(continuity_id)
                runtime = self.content(f"runtime_{continuity_id}")
                runtime["status"] = status
                if status in ("running", "waiting"):
                    runtime["run_id"] = f"run_{status}"
                result = await self.call({"continuity_id": continuity_id})
                self.assertTrue(result["deleted"])
                self.assertTrue(self.gone(continuity_id))

    @covers(
        {"id": "morphing:301e376dcf90", "description": "An existing continuity becomes absent from Brique together with its owned operational Matters and explicit local relations, while already materialized external history remains unchanged."},
        {"id": "invariants:8e39fb599bc0", "description": "A deleted continuity leaves no owned mailbox or runtime behind."},
        {"id": "invariants:0315c05737ac", "description": "A deleted continuity leaves no parent children reference behind."},
        {"id": "invariants:a31adc37937e", "description": "A deleted continuity leaves no Structure reference behind."},
        {"id": "invariants:ceb0fdd8d4d5", "description": "cascade defaults to false."},
        {"id": "invariants:acf2d3a05b93", "description": "Without cascade, children survive and their parent_id becomes empty."},
        {"id": "invariants:20cd2c7bb7b5", "description": "Deletion never creates a closed or archived continuity state."},
        {"id": "invariants:a935ea988874", "description": "The Matter IDs of a continuity are derived from continuity_id as continuity_<id> (header), journal_<id>, mailbox_<id>, and runtime_<id>; callers never bind them."},
        {"id": "invariants:d7bafd918240", "description": "A deleted continuity is always removed from the canonical continuities Structure, and the same rule applies recursively to every cascaded descendant."},
        {"id": "invariants:57daddbf5f3f", "description": "Mutations of the Matters of one continuity are serialized by short critical-section locks keyed by continuity_id inside the agentic_core wrapper process: a lock is held only around a read, recompute and guarded write, never during an LLM inference, an external invoke or a wait; it is never the sole guarantee."},
        {"id": "invariants:ce7d95e192ea", "description": "Every write to a mutable Matter carries expected_revision; a revision conflict causes a bounded read, recompute and retry."},
        {"id": "invariants:7fb44edc83d1", "description": "Revision is opaque concurrency metadata and is never used as an application sequence."},
        {"id": "invariants:9ea0151396a1", "description": "Each Matter mutation is individually atomic; the operation as a whole is a recoverable multi-Matter operation with no rollback, whose global consistency is reconstructed through deterministic, idempotent steps and optimistic concurrency."},
        {"id": "invariants:1a897b361fc6", "description": "Locks held simultaneously are acquired in deterministic continuity_id order; a lock of a parent continuity is never held around a recursive call on a child, the state being revalidated when the call returns."},
        {"id": "invariants:e129321b3923", "description": "Deletion is a recoverable multi-step protocol executed in this order: children (cascade or detach), parent relation cleanup, Structure reference cleanup, runtime Matter, mailbox Matter, journal Matter, continuity header Matter last."},
        {"id": "invariants:11f948b43046", "description": "Deleting the runtime before the mailbox and the continuity prevents any new activation, since pilot.activate and mailbox.send fail on a missing runtime."},
        {"id": "invariants:cc0312349ef6", "description": "Writes to a parent or child Matter and to the canonical continuities Structure carry the same expected_revision guard, read just before the write."},
        {"id": "success:9d4db27a807f", "description": "The target continuity Matter no longer exists."},
        {"id": "success:399e6f1582a5", "description": "Its mailbox and runtime no longer exist."},
        {"id": "success:653ecbd89c0f", "description": "Its parent relation is cleaned when applicable."},
        {"id": "success:f5c2ccc7d5a6", "description": "Its Structure references are removed."},
        {"id": "success:54ba7c083def", "description": "Without cascade, direct children survive as roots."},
    )
    async def test_non_cascade_deletes_owned_state_and_detaches_relations_in_order(self):
        await self.seed_tree()
        self.engine.observations.clear()
        result = await self.call({"continuity_id": "k"})
        self.assertEqual(result, {"continuity_id": "k", "deleted": True, "cascade": False, "detached_children": ["g"], "deleted_children": []})
        self.assertTrue(self.gone("k"))
        self.assertNotIn("parent_id", self.content("continuity_g"))
        self.assertEqual(self.content("continuity_p")["children"], ["s"])
        self.assertNotIn("continuity_k", self.structure_ids())
        mutations = [
            (item["kind"], item["target"])
            for item in self.engine.observations
            if item.get("kind") in {"matter_write", "structure_patch", "matter_delete"}
        ]
        self.assertEqual(mutations, [
            ("matter_write", "/root/agentic/continuity_g"),
            ("matter_write", "/root/agentic/continuity_p"),
            ("structure_patch", "/root/agentic/continuities"),
            ("matter_delete", "/root/agentic/runtime_k"),
            ("matter_delete", "/root/agentic/mailbox_k"),
            ("matter_delete", "/root/agentic/journal_k"),
            ("matter_delete", "/root/agentic/continuity_k"),
        ])
        guarded = [item for item in self.engine.observations if item.get("kind") in {"matter_write", "structure_patch"}]
        self.assertTrue(guarded)
        self.assertTrue(all(item.get("expected_revision") is not None for item in guarded))

    @covers(
        {"id": "invariants:04254b41c5e1", "description": "With cascade, every descendant follows the same deletion semantics."},
        {"id": "success:ac0ab633e479", "description": "With cascade, all descendants are deleted recursively."},
    )
    async def test_cascade_deletes_the_whole_subtree(self):
        await self.seed_tree()
        result = await self.call({"continuity_id": "p", "cascade": True})
        self.assertEqual(sorted(result["deleted_children"]), ["g", "k", "s"])
        self.assertTrue(all(self.gone(item) for item in ("p", "k", "g", "s")))
        self.assertEqual(self.structure_ids(), ["continuity_u"])

    @covers(
        {"id": "invariants:5b0b1e67dac0", "description": "Deleting a continuity never rolls back already materialized external effects."},
        {"id": "invariants:0147186d6e46", "description": "Messages already stored in another continuity are never rewritten or deleted."},
        {"id": "invariants:705c1126a5ae", "description": "A late external result never recreates a deleted continuity."},
        {"id": "invariants:ab24f05823b1", "description": "A continuity already fully deleted yields an idempotent success with deleted false and no side effect."},
        {"id": "success:90031b6294b8", "description": "No historical data stored outside the deleted continuity is altered."},
        {"id": "failure:3b577f1acde9", "description": "Does not pretend rollback when some external effect already existed."},
    )
    async def test_external_history_is_unchanged_and_repeated_deletion_is_idempotent(self):
        await self.seed_tree()
        history = list(self.engine.matters[("/root/agentic", "journal_u")]["lines"])
        await self.call({"continuity_id": "k", "cascade": True})
        self.assertEqual(self.engine.matters[("/root/agentic", "journal_u")]["lines"], history)
        snapshot = self.engine.snapshot()
        again = await self.call({"continuity_id": "k", "cascade": True})
        self.assertEqual((again["deleted"], again["detached_children"], again["deleted_children"]), (False, [], []))
        self.assertEqual(self.engine.snapshot(), snapshot)

    @covers(
        {"id": "invariants:733b92fcb2af", "description": "Each step treats an already absent or already cleaned target as an idempotent success when the remaining state is consistent; the absence of the continuity header Matter marks completion; a continuity header present without its mailbox, runtime or journal is a detectable partial deletion completed by re-running the deletion."},
        {"id": "failure:eb9fe888485c", "description": "A partial deletion must remain explicitly detectable and recoverable rather than being reported as complete."},
    )
    async def test_partial_deletion_is_detectable_and_a_rerun_completes_it(self):
        await self.create("partial")
        self.engine.inject("matter.delete", "/root/agentic/mailbox_partial", FakeEngineError("unavailable", "injected delete failure"))
        answer = await self.response({"continuity_id": "partial"})
        self.assertEqual(answer["status"], "error")
        self.assertNotIn(("/root/agentic", "runtime_partial"), self.engine.matters)
        self.assertIn(("/root/agentic", "continuity_partial"), self.engine.matters)
        self.assertTrue((await self.call({"continuity_id": "partial"}))["deleted"])
        self.assertTrue(self.gone("partial"))

    @covers({"id": "failure:dda2025b70dd", "description": "Fails if the target continuity bundle is internally inconsistent."})
    async def test_incoherent_bundle_is_rejected_without_change(self):
        await self.create("incoherent")
        self.engine.matters[("/root/agentic", "mailbox_incoherent")]["content"]["continuity_id"] = "other"
        before = self.engine.snapshot()
        answer = await self.response({"continuity_id": "incoherent"})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "conflict"))
        self.assertEqual(self.engine.snapshot(), before)

    @covers({"id": "failure:f1971d52e3f4", "description": "Fails if a required relation cleanup cannot be completed coherently."})
    async def test_relation_cleanup_failure_stops_before_owned_state_is_removed(self):
        await self.create("related")
        self.engine.inject("structure.patch", "/root/agentic/continuities", FakeEngineError("unavailable", "injected structure failure"))
        answer = await self.response({"continuity_id": "related"})
        self.assertEqual(answer["status"], "error")
        self.assertTrue(all(("/root/agentic", f"{kind}_related") in self.engine.matters for kind in ("continuity", "mailbox", "runtime")))

    @covers({"id": "invariants:6f324fb39a0a", "description": "A deleted continuity leaves no reading cursor behind: the cursors of every reader on it are removed before its header, so that a rerun of an interrupted deletion finishes the cleaning."})
    async def test_reading_cursors_of_the_deleted_continuity_are_removed(self):
        await self.create("cursor")
        descriptor = {
            "objective": {"name": "reading_cursors", "type": "reading"},
            "functional": {"format": "json", "schema_ref": "/root/agentic/continuity/schema/reading_data"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create("reading_cursors", descriptor, {"cursors": [
            {"reader": "user:1", "lineage_id": "cursor", "seq": 3},
            {"reader": "user:1", "lineage_id": "other", "seq": 7},
        ]}, context="/root/agentic")
        await self.call({"continuity_id": "cursor"})
        self.assertEqual(self.content("reading_cursors")["cursors"], [{"reader": "user:1", "lineage_id": "other", "seq": 7}])

    @covers({"id": "failure:e3ac89884159", "description": "Fails explicitly with a concurrency failure when the bounded retries on revision conflict are exhausted."})
    async def test_exhausted_revision_conflicts_fail_before_deletion(self):
        await self.create("conflicted")
        self.engine.inject(
            "structure.patch", "/root/agentic/continuities",
            FakeEngineError("refused", "injected revision mismatch", {"reason": "revision_mismatch"}), times=12,
        )
        answer = await self.response({"continuity_id": "conflicted"})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "conflict"))
        self.assertIn(("/root/agentic", "continuity_conflicted"), self.engine.matters)

    @covers(
        {"id": "invariants:7b4a09146ae9", "description": "A continuity that belongs to a lineage of successions is deleted only with cascade, which removes the whole lineage, newest generation first."},
        {"id": "failure:6ed51fd1daa6", "description": "Fails when the continuity belongs to a lineage of successions and cascade is not requested."},
    )
    async def test_lineage_is_deleted_whole_or_refused(self):
        await self.create("c1")
        await self.create("c1_g2", predecessor_id="c1", lineage_id="c1", generation=2)
        await self.create("c1_g3", predecessor_id="c1_g2", lineage_id="c1", generation=3)
        first = self.content("continuity_c1")
        second = self.content("continuity_c1_g2")
        first.update(status="archived", successor_id="c1_g2")
        second.update(status="archived", successor_id="c1_g3")
        before = self.engine.snapshot()
        for member in ("c1", "c1_g2", "c1_g3"):
            answer = await self.response({"continuity_id": member})
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "refused"))
            self.assertEqual(self.engine.snapshot(), before)
        result = await self.call({"continuity_id": "c1_g2", "cascade": True})
        self.assertTrue(result["deleted"])
        self.assertTrue(all(self.gone(member) for member in ("c1", "c1_g2", "c1_g3")))
