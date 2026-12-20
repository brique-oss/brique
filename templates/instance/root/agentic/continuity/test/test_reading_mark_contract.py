from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class ReadingMarkMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/continuity/reading.mark'
    MATTER_CONTEXT = "/root/agentic"

    @covers({"id": "failure:d219fe846153", "description": "Fails with an invalid request when lineage_id or reader is empty or seq is not a non-negative integer, and writes nothing."}, capacity="/root/agentic/continuity/reading.mark")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class ReadingMarkContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/continuity/reading.mark"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        descriptor = {
            "objective": {"name": "continuity", "type": "continuity"},
            "functional": {"format": "json", "schema_ref": "/root/agentic/continuity/schema/continuity_data"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        ids = {"l1", "l2", "l3", "shared", *(f"l{i}" for i in range(1, 21))}
        for continuity_id in ids:
            await self.port.matter_create(
                f"continuity_{continuity_id}", descriptor,
                {"id": continuity_id, "lineage_id": continuity_id}, context="/root/agentic",
            )

    async def mark(self, lineage_id="l1", seq=3, **extra):
        return await self.call({"lineage_id": lineage_id, "seq": seq, **extra})

    def cursors(self):
        content = self.engine.matters[("/root/agentic", "reading_cursors")]["content"]
        return {(item["reader"], item["lineage_id"]): item["seq"] for item in content["cursors"]}

    @covers(
        {"id": "morphing:455bdd99ef61", "description": "A reader and the line up to which they have read a conversation become that reader's cursor on that conversation, moved forward only."},
        {"id": "invariants:47d3ec120cc0", "description": "The cursor of a reader on a lineage never moves back: it becomes the greater of the stored value and seq."},
        {"id": "invariants:25e6fb18ab70", "description": "A mark that does not move the cursor writes nothing."},
        {"id": "invariants:35f0148a58ce", "description": "The answer carries the cursor after the mark and whether it moved forward."},
        {"id": "success:8e702874ff92", "description": "The cursor of the reader on the lineage is at least seq."},
    )
    async def test_cursor_moves_forward_only_and_noop_writes_nothing(self):
        first = await self.mark(seq=10)
        self.assertEqual((first["lineage_id"], first["reader"], first["seq"], first["changed"]), ("l1", "user:1", 10, True))
        before = self.engine.snapshot()
        writes = len([item for item in self.engine.observations if item.get("kind") == "matter_write" and item.get("target") == "/root/agentic/reading_cursors"])
        back = await self.mark(seq=4)
        same = await self.mark(seq=10)
        self.assertEqual((back["seq"], back["changed"], same["changed"]), (10, False, False))
        self.assertEqual(self.engine.snapshot(), before)
        self.assertEqual(len([item for item in self.engine.observations if item.get("kind") == "matter_write" and item.get("target") == "/root/agentic/reading_cursors"]), writes)
        ahead = await self.mark(seq=12)
        self.assertEqual((ahead["seq"], ahead["changed"], self.cursors()[("user:1", "l1")]), (12, True, 12))

    @covers(
        {"id": "invariants:9bf5d0f92f64", "description": "The reading_cursors Matter is created empty on first use, in the same operation as the first mark."},
        {"id": "invariants:83b8c362265e", "description": "A mark never touches the cursors of other lineages or of other readers."},
    )
    async def test_first_use_creates_the_canonical_matter_and_marks_are_isolated(self):
        self.assertNotIn(("/root/agentic", "reading_cursors"), self.engine.matters)
        await self.mark("l1", 5)
        await self.mark("l2", 8)
        await self.mark("l1", 6, reader="someone:2")
        await self.mark("l1", 20)
        matter = self.engine.matters[("/root/agentic", "reading_cursors")]
        self.assertEqual(matter["descriptor"]["schema_ref"], "/root/agentic/continuity/schema/reading_data")
        self.assertEqual(self.cursors(), {("user:1", "l1"): 20, ("user:1", "l2"): 8, ("someone:2", "l1"): 6})
        creates = [item for item in self.engine.observations if item.get("kind") == "matter_create" and item.get("target") == "/root/agentic/reading_cursors"]
        self.assertEqual(len(creates), 1)

    @covers({"id": "invariants:3c92b60b69d6", "description": "Marks that arrive together are all kept: the write is guarded by expected_revision and retried on conflict."})
    async def test_concurrent_marks_are_guarded_and_keep_the_maximum(self):
        await asyncio.gather(*(self.mark(f"l{i}", i) for i in range(1, 21)))
        self.assertEqual(self.cursors(), {("user:1", f"l{i}"): i for i in range(1, 21)})
        await asyncio.gather(*(self.mark("shared", value) for value in (3, 9, 5, 7, 1)))
        self.assertEqual(self.cursors()[("user:1", "shared")], 9)
        writes = [item for item in self.engine.observations if item.get("kind") == "matter_write" and item.get("target") == "/root/agentic/reading_cursors"]
        self.assertTrue(writes)
        self.assertTrue(all(item.get("expected_revision") is not None for item in writes))

    @covers(
        {"id": "invariants:49f6e3d34995", "description": "A mark requires the continuity it names to exist: a cursor never outlives the conversation it names, and a late mark of a conversation just deleted creates nothing."},
        {"id": "failure:7792090b5b1c", "description": "Fails not found when the continuity named by lineage_id does not exist, and writes nothing."},
        {"id": "failure:d219fe846153", "description": "Fails with an invalid request when lineage_id or reader is empty or seq is not a non-negative integer, and writes nothing."},
    )
    async def test_invalid_or_absent_conversations_write_nothing(self):
        before = self.engine.snapshot()
        for params, code in (
            ({"lineage_id": "ghost", "seq": 1}, "not_found"),
            ({"lineage_id": "", "seq": 1}, "invalid"),
            ({"lineage_id": "l1", "seq": -1}, "invalid"),
            ({"lineage_id": "l1", "seq": True}, "invalid"),
            ({"lineage_id": "l1", "seq": 1, "reader": ""}, "invalid"),
        ):
            answer = await self.response(params)
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", code))
            self.assertEqual(self.engine.snapshot(), before)
