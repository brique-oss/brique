from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class ContinuityRemove_ownedContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/continuity/continuity.remove_owned"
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

    async def protocol_call(self, **params):
        return await self.wrapper.call(self.CAPACITY_REF, params, caller_context="/root/agentic/continuity", caller_capacity="continuity.delete")

    @covers(
        {"id": "invariants:de90b1744764", "description": "Only continuity.delete may invoke this stage, after it has verified the target identity and established its deletion plan."},
        {"id": "failure:a7c3fe40c835", "description": "An invocation from outside continuity.delete is refused before any mutation."},
    )
    async def test_untrusted_call_cannot_mutate(self):
        await self.seed_tree()
        before = self.engine.snapshot()
        result = await self.response({"continuity_id": "k", "cascade": True, "children": ["g"], "parent_id": "p"})
        self.assertEqual((result["status"], result["error"]["code"]), ("error", "refused"))
        self.assertEqual(self.engine.snapshot(), before)

    @covers(
        {"id": "morphing:66e4a1d6d90c", "description": "A relation-clean target continuity bundle becomes absent from Brique persistent Matter state."},
        {"id": "invariants:8fffed97d38c", "description": "Physical deletion of each Matter is delegated to matter.delete."},
        {"id": "invariants:e6f2a8536991", "description": "Deletion of one owned Matter does not imply deletion of unrelated Matters."},
        {"id": "invariants:df7439dfa1da", "description": "No external history is deleted."},
        {"id": "invariants:889b12e23409", "description": "The Matters to delete are runtime_<id>, mailbox_<id>, journal_<id>, and continuity_<id> (header), derived from continuity_id, in that order."},
        {"id": "invariants:733b92fcb2af", "description": "Each step treats an already absent or already cleaned target as an idempotent success when the remaining state is consistent; the absence of the continuity header Matter marks completion; a continuity header present without its mailbox, runtime or journal is a detectable partial deletion completed by re-running the deletion."},
        {"id": "invariants:11f948b43046", "description": "Deleting the runtime before the mailbox and the continuity prevents any new activation, since pilot.activate and mailbox.send fail on a missing runtime."},
    )
    async def test_owned_bundle_removed_in_order_without_external_history_mutation(self):
        await self.seed_tree()
        await self.wrapper.call("/root/agentic/continuity/continuity.unlink", {"continuity_id": "k", "cascade": False, "children": ["g"], "parent_id": "p"}, caller_context="/root/agentic/continuity", caller_capacity="continuity.delete")
        external = list(self.engine.matters[("/root/agentic", "journal_u")]["lines"])
        self.engine.observations.clear()
        self.assertEqual(await self.protocol_call(continuity_id="k"), {"continuity_id": "k"})
        self.assertTrue(self.gone("k"))
        self.assertFalse(self.gone("u"))
        self.assertEqual(self.engine.matters[("/root/agentic", "journal_u")]["lines"], external)
        deleted = [x["target"] for x in self.engine.observations if x.get("kind") == "matter_delete"]
        self.assertEqual(deleted, [f"/root/agentic/{kind}_k" for kind in ("runtime", "mailbox", "journal", "continuity")])
        before = self.engine.snapshot()
        await self.protocol_call(continuity_id="k")
        self.assertEqual(self.engine.snapshot(), before)
