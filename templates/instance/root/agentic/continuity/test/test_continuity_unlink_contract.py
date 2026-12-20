from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class ContinuityUnlinkContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/continuity/continuity.unlink"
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
        {"id": "morphing:05135cad3f79", "description": "A continuity scheduled for deletion becomes detached from its children, parent and canonical Structure."},
        {"id": "invariants:0315c05737ac", "description": "A deleted continuity leaves no parent children reference behind."},
        {"id": "invariants:a31adc37937e", "description": "A deleted continuity leaves no Structure reference behind."},
        {"id": "invariants:acf2d3a05b93", "description": "Without cascade, children survive and their parent_id becomes empty."},
        {"id": "invariants:d7bafd918240", "description": "A deleted continuity is always removed from the canonical continuities Structure, and the same rule applies recursively to every cascaded descendant."},
        {"id": "invariants:cc0312349ef6", "description": "Writes to a parent or child Matter and to the canonical continuities Structure carry the same expected_revision guard, read just before the write."},
        {"id": "invariants:6f324fb39a0a", "description": "A deleted continuity leaves no reading cursor behind: the cursors of every reader on it are removed before its header, so that a rerun of an interrupted deletion finishes the cleaning."},
    )
    async def test_detach_cleanup_preserves_owned_matters_until_next_stage(self):
        await self.seed_tree()
        descriptor = {"functional": {"format": "json", "schema_ref": "/root/agentic/continuity/schema/reading_data"}, "brique": {"substance_mode": "brique", "substance_type": "text"}}
        await self.port.matter_create("reading_cursors", descriptor, {"cursors": [{"reader": "user:1", "lineage_id": "k", "seq": 1}, {"reader": "user:1", "lineage_id": "u", "seq": 1}]}, context="/root/agentic")
        result = await self.protocol_call(continuity_id="k", cascade=False, children=["g"], parent_id="p")
        self.assertEqual(result, {"detached_children": ["g"], "deleted_children": []})
        self.assertNotIn("k", self.content("continuity_p")["children"])
        self.assertIsNone(self.content("continuity_g").get("parent_id"))
        self.assertNotIn("continuity_k", self.structure_ids())
        self.assertFalse(self.gone("k"))
        self.assertFalse(self.gone("g"))
        self.assertEqual(self.content("reading_cursors")["cursors"], [{"reader": "user:1", "lineage_id": "u", "seq": 1}])

    @covers(
        {"id": "invariants:04254b41c5e1", "description": "With cascade, every descendant follows the same deletion semantics."},
    )
    async def test_cascade_uses_recursive_deletion(self):
        await self.seed_tree()
        result = await self.protocol_call(continuity_id="p", cascade=True, children=["k", "s"], parent_id=None)
        self.assertEqual(sorted(result["deleted_children"]), ["g", "k", "s"])
        self.assertTrue(all(self.gone(item) for item in ("g", "k", "s")))
        self.assertFalse(self.gone("p"))
        self.assertEqual(self.structure_ids(), ["continuity_u"])
