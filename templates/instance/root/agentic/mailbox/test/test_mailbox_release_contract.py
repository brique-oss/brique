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


class MailboxReleaseContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/mailbox/mailbox.release"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        await configure_experiment(self)

    async def seed_mailbox(self, attempts=0):
        await seed_mailbox(self)
        claimed = self.engine.matters[("/root/agentic", "mailbox_c1")]["content"]["entries"][0]
        if attempts:
            claimed["attempts"] = attempts

    def content(self, matter_id):
        return self.engine.matters[("/root/agentic", matter_id)]["content"]

    @covers(
        {"id": "morphing:bcdd9592fd83", "description": "An incompletely consumed mailbox entry owned by a run becomes pending again without reverting any durable or external effect."},
        {"id": "invariants:1098a957e620", "description": "Only the run owning the claimed entry may release it."},
        {"id": "invariants:ae7e52199f74", "description": "Release changes mailbox consumption state only."},
        {"id": "invariants:f79e838cdaee", "description": "The durable message is never deleted or mutated."},
        {"id": "invariants:8d8f4687c233", "description": "Release never means rollback."},
        {"id": "invariants:4d1e934dc755", "description": "Already emitted intentions are never automatically replayed."},
        {"id": "invariants:9ac8cc844e7e", "description": "Already materialized external effects remain real."},
        {"id": "invariants:5d1f19bbf377", "description": "The entry keeps its original message_id, priority, and referenced message seq."},
        {"id": "invariants:57daddbf5f3f", "description": "Mutations of the Matters of one continuity are serialized by short critical-section locks keyed by continuity_id inside the agentic_core wrapper process: a lock is held only around a read, recompute and guarded write, never during an LLM inference, an external invoke or a wait; it is never the sole guarantee."},
        {"id": "invariants:ce7d95e192ea", "description": "Every write to a mutable Matter carries expected_revision; a revision conflict causes a bounded read, recompute and retry."},
        {"id": "invariants:7fb44edc83d1", "description": "Revision is opaque concurrency metadata and is never used as an application sequence."},
        {"id": "invariants:80a4671bfb32", "description": "The operation mutates a single Matter through one matter.write guarded by expected_revision, and is atomic at the engine level for that Matter only."},
        {"id": "success:f6afcb7107d1", "description": "The targeted entry is verified as claimed by run_id."},
        {"id": "success:e212abd5cb17", "description": "status becomes pending, or failed when the release reports the third failed treatment."},
        {"id": "success:b0de098725b0", "description": "claimed_by becomes empty."},
        {"id": "success:c27c78230b5a", "description": "The entry becomes eligible for a later mailbox.read according to its existing priority and message seq, unless it is parked."},
    )
    async def test_release_returns_entry_to_pending_with_one_guarded_write(self):
        await self.seed_mailbox()
        history = list(self.engine.matters[("/root/agentic", "journal_c1")]["lines"])
        runtime = dict(self.content("runtime_c1"))
        self.engine.observations.clear()
        result = await self.call({"continuity_id": "c1", "message_id": "m1", "run_id": "R1"})
        self.assertEqual(result, {"continuity_id": "c1", "message_id": "m1", "released": True, "attempts": 0, "parked": False})
        released = self.content("mailbox_c1")["entries"][0]
        self.assertEqual(released, {"message_id": "m1", "priority": "normal", "status": "pending"})
        self.assertEqual(self.engine.matters[("/root/agentic", "journal_c1")]["lines"], history)
        self.assertEqual(self.content("runtime_c1"), runtime)
        mutations = [item for item in self.engine.observations if item.get("kind") in {"matter_write", "matter_append", "matter_create", "matter_delete", "structure_patch"}]
        self.assertEqual([(item["kind"], item["target"]) for item in mutations], [("matter_write", "/root/agentic/mailbox_c1")])
        self.assertIsNotNone(mutations[0]["expected_revision"])

    @covers(
        {"id": "invariants:7a2f874dd776", "description": "A release that reports a failed treatment (failed true) counts one attempt on the entry (attempts)."},
        {"id": "invariants:7dc90108ab0c", "description": "An entry whose treatment failed for the third time is parked: its status becomes failed instead of pending, it is never claimed again, and the messages after it are no longer blocked by it."},
        {"id": "failure:32136ca61846", "description": "Fails if the entry is parked (status failed): a parked message is not released again."},
    )
    async def test_failed_release_counts_attempts_and_third_failure_parks(self):
        await self.seed_mailbox(attempts=2)
        result = await self.call({"continuity_id": "c1", "message_id": "m1", "run_id": "R1", "failed": True})
        self.assertEqual((result["attempts"], result["parked"]), (3, True))
        entry = self.content("mailbox_c1")["entries"][0]
        self.assertEqual((entry["status"], entry["attempts"], entry.get("claimed_by")), ("failed", 3, None))
        before = self.engine.snapshot()
        answer = await self.response({"continuity_id": "c1", "message_id": "m1", "run_id": "R1"})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "refused"))
        self.assertEqual(self.engine.snapshot(), before)

    @covers(
        {"id": "invariants:6c24ccfabf22", "description": "A pending entry cannot be released."},
        {"id": "failure:2f9b52795e61", "description": "Fails if the mailbox does not belong to continuity_id."},
        {"id": "failure:be4d8fb65d8e", "description": "Fails if the entry does not exist."},
        {"id": "failure:526f997b539d", "description": "Fails if the entry is already pending."},
        {"id": "failure:47174bca0a5f", "description": "Fails if claimed_by differs from run_id."},
        {"id": "failure:4761edbecc4c", "description": "Failure leaves mailbox state unchanged."},
    )
    async def test_invalid_entry_states_fail_without_mutation(self):
        await self.seed_mailbox()
        before = self.engine.snapshot()
        for message_id, run_id, code in (("m1", "R2", "refused"), ("m2", "R1", "refused"), ("ghost", "R1", "not_found")):
            answer = await self.response({"continuity_id": "c1", "message_id": message_id, "run_id": run_id})
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", code))
            self.assertEqual(self.engine.snapshot(), before)
        self.content("mailbox_c1")["continuity_id"] = "other"
        foreign = self.engine.snapshot()
        answer = await self.response({"continuity_id": "c1", "message_id": "m1", "run_id": "R1"})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "conflict"))
        self.assertEqual(self.engine.snapshot(), foreign)

    @covers({"id": "failure:e3ac89884159", "description": "Fails explicitly with a concurrency failure when the bounded retries on revision conflict are exhausted."})
    async def test_exhausted_conflicts_leave_release_uncommitted(self):
        await self.seed_mailbox()
        before = self.engine.snapshot()
        self.engine.inject(
            "matter.write", "/root/agentic/mailbox_c1",
            FakeEngineError("refused", "injected revision mismatch", {"reason": "revision_mismatch"}), times=12,
        )
        answer = await self.response({"continuity_id": "c1", "message_id": "m1", "run_id": "R1"})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "conflict"))
        self.assertEqual(self.engine.snapshot(), before)
