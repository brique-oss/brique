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
journal_message = _support.journal_message


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class MailboxReadContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/mailbox/mailbox.read"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        await configure_experiment(self)

    async def seed_mailbox(self):
        await seed_mailbox(self)
        framework = self.engine.matters[("/root/agentic", "journal_c1")]["lines"][0]
        self.engine.matters[("/root/agentic", "journal_c1")]["lines"] = [
            framework,
            journal_message(2, "n1", content="normal one"),
            journal_message(3, "k2", "control", {"action": "resume"}),
            journal_message(4, "n3", content="normal three"),
            journal_message(5, "k4", "control", {"action": "resume"}),
            journal_message(6, "x5", "capacity_response", {"response": {"status": "ok"}}),
        ]
        self.engine.matters[("/root/agentic", "mailbox_c1")]["content"]["entries"] = [
            {"message_id": "n3", "priority": "normal", "status": "pending"},
            {"message_id": "k4", "priority": "control", "status": "pending"},
            {"message_id": "n1", "priority": "normal", "status": "pending"},
            {"message_id": "x5", "priority": "expected", "status": "claimed", "claimed_by": "R1"},
            {"message_id": "k2", "priority": "control", "status": "pending"},
        ]
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)

    def content(self, matter_id):
        return self.engine.matters[("/root/agentic", matter_id)]["content"]

    async def read(self, priority="normal", run_id="R1", **extra):
        params = {"continuity_id": "c1", "run_id": run_id, "priority": priority}
        params.update(extra)
        return await self.call(params)

    @covers(
        {"id": "morphing:5a8f137c634d", "description": "A mailbox containing pending eligible work becomes a mailbox where the deterministic next entry is exclusively claimed by the active run."},
        {"id": "invariants:76d83fa82ec8", "description": "Only the current runtime.run_id may claim mailbox work."},
        {"id": "invariants:1dce670b416c", "description": "Selection and claim form one atomic mailbox mutation: a single matter.write guarded by expected_revision; on conflict the mailbox is re-read and the selection recomputed."},
        {"id": "invariants:a7331dc42f6c", "description": "One mailbox entry can have at most one owner."},
        {"id": "invariants:620ce0767e80", "description": "Only pending entries are eligible."},
        {"id": "invariants:a55fba84a370", "description": "Expected entries captured by an active wait group are never selected by mailbox.read."},
        {"id": "invariants:c801cd948cbc", "description": "Only entries of the requested priority class, normal or control, are selected; priority classes are never mixed."},
        {"id": "invariants:78d6531b56e6", "description": "Within one priority, the referenced continuity message with the lowest seq is selected first."},
        {"id": "invariants:cb6d032a1c6c", "description": "Physical order of mailbox.entries is irrelevant."},
        {"id": "invariants:6698b04dfe94", "description": "The journal is never mutated by mailbox.read."},
        {"id": "invariants:57daddbf5f3f", "description": "Mutations of the Matters of one continuity are serialized by short critical-section locks keyed by continuity_id inside the agentic_core wrapper process: a lock is held only around a read, recompute and guarded write, never during an LLM inference, an external invoke or a wait; it is never the sole guarantee."},
        {"id": "invariants:ce7d95e192ea", "description": "Every write to a mutable Matter carries expected_revision; a revision conflict causes a bounded read, recompute and retry."},
        {"id": "invariants:7fb44edc83d1", "description": "Revision is opaque concurrency metadata and is never used as an application sequence."},
        {"id": "invariants:80a4671bfb32", "description": "The operation mutates a single Matter through one matter.write guarded by expected_revision, and is atomic at the engine level for that Matter only."},
        {"id": "success:aa894e9aeafe", "description": "The next eligible entry of the requested priority class is selected deterministically."},
        {"id": "success:9a34ba562b46", "description": "The selected entry becomes status claimed."},
        {"id": "success:9cd011ef36a3", "description": "claimed_by becomes the provided run_id."},
        {"id": "success:13c704bdf4a7", "description": "The returned message_id references the canonical durable message in the journal."},
    )
    async def test_selection_is_deterministic_exclusive_and_one_guarded_write(self):
        await self.seed_mailbox()
        history = list(self.engine.matters[("/root/agentic", "journal_c1")]["lines"])
        self.engine.observations.clear()
        normal = await self.read("normal")
        control = await self.read("control")
        self.assertEqual((normal["message_id"], normal["seq"], normal["status"], normal["claimed_by"]), ("n1", 2, "claimed", "R1"))
        self.assertEqual((control["message_id"], control["seq"]), ("k2", 3))
        entries = {item["message_id"]: item for item in self.content("mailbox_c1")["entries"]}
        self.assertEqual((entries["n1"]["status"], entries["n1"]["claimed_by"]), ("claimed", "R1"))
        self.assertEqual((entries["k2"]["status"], entries["k2"]["claimed_by"]), ("claimed", "R1"))
        self.assertEqual(self.engine.matters[("/root/agentic", "journal_c1")]["lines"], history)
        mutations = [item for item in self.engine.observations if item.get("kind") == "matter_write"]
        self.assertEqual([item["target"] for item in mutations], ["/root/agentic/mailbox_c1", "/root/agentic/mailbox_c1"])
        self.assertTrue(all(item.get("expected_revision") is not None for item in mutations))

    @covers(
        {"id": "invariants:91c8625f0db2", "description": "With kind user, only normal entries whose durable message has kind user are eligible; other normal messages keep waiting for their own treatment."},
        {"id": "invariants:7db1a2e1ac2f", "description": "A parked entry (status failed) is never claimed."},
        {"id": "invariants:6b9fb1406ed9", "description": "A mailbox entry whose message_id matches no durable message in the journal is never eligible for claim."},
        {"id": "success:feb064f796eb", "description": "No available eligible message is a valid empty result rather than an execution error."},
    )
    async def test_kind_filter_parked_and_uncommitted_entries_are_never_claimed(self):
        await self.seed_mailbox()
        mailbox = self.content("mailbox_c1")
        mailbox["entries"] = [
            {"message_id": "x5", "priority": "normal", "status": "pending"},
            {"message_id": "n1", "priority": "normal", "status": "failed", "attempts": 3},
            {"message_id": "ghost", "priority": "normal", "status": "pending"},
            {"message_id": "n3", "priority": "normal", "status": "pending"},
        ]
        user = await self.read("normal", kind="user")
        self.assertEqual(user["message_id"], "n3")
        empty = await self.read("normal", kind="user")
        self.assertEqual((empty["message_id"], empty["status"]), (None, "empty"))
        remaining = {item["message_id"]: item["status"] for item in mailbox["entries"]}
        self.assertEqual(remaining["x5"], "pending")
        self.assertEqual(remaining["n1"], "failed")
        self.assertEqual(remaining["ghost"], "pending")

    @covers(
        {"id": "invariants:9fbde4b60c7e", "description": "The priority parameter accepts only normal or control; expected is forbidden because expected entries are captured directly by mailbox.send."},
        {"id": "failure:2ad5be96847a", "description": "Fails if continuity, mailbox, or runtime are inconsistent."},
        {"id": "failure:1f14be1eb564", "description": "Fails if run_id is not the current runtime.run_id."},
        {"id": "failure:3283053bbe42", "description": "Fails if mailbox ownership state is internally contradictory."},
        {"id": "failure:db62b407ee31", "description": "Fails if priority is expected or is not one of normal or control."},
        {"id": "failure:2748f9f402fa", "description": "Does not alter any entry when ownership validation fails."},
    )
    async def test_invalid_ownership_priority_and_state_fail_without_mutation(self):
        await self.seed_mailbox()
        before = self.engine.snapshot()
        for priority, run_id, code in (("normal", "R2", "refused"), ("expected", "R1", "invalid"), ("urgent", "R1", "invalid")):
            answer = await self.response({"continuity_id": "c1", "run_id": run_id, "priority": priority})
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", code))
            self.assertEqual(self.engine.snapshot(), before)
        self.content("mailbox_c1")["entries"] = [{"message_id": "n1", "priority": "normal", "status": "claimed"}]
        contradictory = self.engine.snapshot()
        answer = await self.response({"continuity_id": "c1", "run_id": "R1", "priority": "normal"})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "conflict"))
        self.assertEqual(self.engine.snapshot(), contradictory)
        self.engine.matters.pop(("/root/agentic", "runtime_c1"))
        self.assertEqual((await self.response({"continuity_id": "c1", "run_id": "R1", "priority": "normal"}))["error"]["code"], "conflict")

    @covers({"id": "failure:e3ac89884159", "description": "Fails explicitly with a concurrency failure when the bounded retries on revision conflict are exhausted."})
    async def test_exhausted_conflicts_fail_explicitly(self):
        await self.seed_mailbox()
        self.engine.inject(
            "matter.write", "/root/agentic/mailbox_c1",
            FakeEngineError("refused", "injected revision mismatch", {"reason": "revision_mismatch"}), times=12,
        )
        answer = await self.response({"continuity_id": "c1", "run_id": "R1", "priority": "normal"})
        self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "conflict"))
