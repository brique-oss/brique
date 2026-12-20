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
seed_mailbox = _support.seed_mailbox


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class MailboxAckContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/mailbox/mailbox.ack"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        await configure_experiment(self)

    async def seed_mailbox(self):
        await seed_mailbox(self)

    def content(self, matter_id):
        return self.engine.matters[("/root/agentic", matter_id)]["content"]

    @covers(
        {"id": "morphing:a0645a22e09a", "description": "A successfully consumed claimed mailbox entry becomes absent from the mailbox while its durable message remains part of continuity history."},
        {"id": "invariants:b28d7d854f70", "description": "Only the run owning the claimed entry may acknowledge it."},
        {"id": "invariants:f2842f02980d", "description": "Acknowledgement removes mailbox consumption state only."},
        {"id": "invariants:1487382af7ed", "description": "The durable message referenced by message_id is never deleted or mutated."},
        {"id": "invariants:78f5ba4b248c", "description": "An acknowledged message cannot later be reinserted with the same message id."},
        {"id": "invariants:be9208c4eb06", "description": "Acknowledgement produces no replay, wake, or cognitive effect."},
        {"id": "invariants:57daddbf5f3f", "description": "Mutations of the Matters of one continuity are serialized by short critical-section locks keyed by continuity_id inside the agentic_core wrapper process: a lock is held only around a read, recompute and guarded write, never during an LLM inference, an external invoke or a wait; it is never the sole guarantee."},
        {"id": "invariants:ce7d95e192ea", "description": "Every write to a mutable Matter carries expected_revision; a revision conflict causes a bounded read, recompute and retry."},
        {"id": "invariants:7fb44edc83d1", "description": "Revision is opaque concurrency metadata and is never used as an application sequence."},
        {"id": "invariants:80a4671bfb32", "description": "The operation mutates a single Matter through one matter.write guarded by expected_revision, and is atomic at the engine level for that Matter only."},
        {"id": "success:f6afcb7107d1", "description": "The targeted entry is verified as claimed by run_id."},
        {"id": "success:e474c86bfe59", "description": "The mailbox entry is removed by one mailbox write guarded by expected_revision."},
        {"id": "success:21f4e31bec71", "description": "The durable message remains untouched in the journal."},
    )
    async def test_ack_removes_only_the_owned_entry_with_one_guarded_write(self):
        await self.seed_mailbox()
        history = list(self.engine.matters[("/root/agentic", "journal_c1")]["lines"])
        runtime = dict(self.content("runtime_c1"))
        self.engine.observations.clear()
        result = await self.call({"continuity_id": "c1", "message_id": "m1", "run_id": "R1"})
        self.assertEqual(result, {"continuity_id": "c1", "message_id": "m1", "acknowledged": True})
        self.assertEqual([item["message_id"] for item in self.content("mailbox_c1")["entries"]], ["m2"])
        self.assertEqual(self.engine.matters[("/root/agentic", "journal_c1")]["lines"], history)
        self.assertEqual(self.content("runtime_c1"), runtime)
        mutations = [item for item in self.engine.observations if item.get("kind") in {"matter_write", "matter_append", "matter_create", "matter_delete", "structure_patch"}]
        self.assertEqual([(item["kind"], item["target"]) for item in mutations], [("matter_write", "/root/agentic/mailbox_c1")])
        self.assertIsNotNone(mutations[0]["expected_revision"])
        calls = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertEqual(calls, ["/root/agentic/mailbox/mailbox.ack"])

    @covers(
        {"id": "invariants:35d1989089c9", "description": "A pending entry cannot be acknowledged."},
        {"id": "failure:412526cbcc02", "description": "Fails if the entry does not exist according to the chosen technical not-found policy."},
        {"id": "failure:49d0ba107032", "description": "Fails if the entry is pending."},
        {"id": "failure:47174bca0a5f", "description": "Fails if claimed_by differs from run_id."},
        {"id": "failure:4761edbecc4c", "description": "Failure leaves mailbox state unchanged."},
    )
    async def test_pending_foreign_and_missing_entries_fail_without_mutation(self):
        await self.seed_mailbox()
        before = self.engine.snapshot()
        for message_id, run_id, code in (("m1", "R2", "refused"), ("m2", "R1", "refused"), ("ghost", "R1", "not_found")):
            answer = await self.response({"continuity_id": "c1", "message_id": message_id, "run_id": run_id})
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", code))
            self.assertEqual(self.engine.snapshot(), before)

    @covers({"id": "failure:2f9b52795e61", "description": "Fails if the mailbox does not belong to continuity_id."})
    async def test_foreign_mailbox_is_a_consistency_failure(self):
        await self.seed_mailbox()
        self.content("mailbox_c1")["continuity_id"] = "other"
        before = self.engine.snapshot()
        answer = await self.response({"continuity_id": "c1", "message_id": "m1", "run_id": "R1"})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "conflict"))
        self.assertEqual(self.engine.snapshot(), before)

    @covers({"id": "failure:e3ac89884159", "description": "Fails explicitly with a concurrency failure when the bounded retries on revision conflict are exhausted."})
    async def test_exhausted_conflicts_leave_mailbox_unchanged(self):
        await self.seed_mailbox()
        before = self.engine.snapshot()
        self.engine.inject(
            "matter.write", "/root/agentic/mailbox_c1",
            FakeEngineError("refused", "injected revision mismatch", {"reason": "revision_mismatch"}), times=12,
        )
        answer = await self.response({"continuity_id": "c1", "message_id": "m1", "run_id": "R1"})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "conflict"))
        self.assertEqual(self.engine.snapshot(), before)
