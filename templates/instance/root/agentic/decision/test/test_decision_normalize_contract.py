from __future__ import annotations

from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class DecisionNormalizeContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = "/root/agentic/decision/decision.normalize"

    async def normalize(self, output, pilot=None, used=()):
        return await self.call({"pilot": pilot or {}, "output": output, "used_intention_ids": list(used)})

    @covers(
        {"id": "morphing:307dfb966b81", "description": "A raw decision with its pilot definition and previously used intention identifiers becomes the mechanically normalized decision and its repairs."},
        {"id": "invariants:da9e8e0029ac", "description": "Missing intention identifiers are assigned and already used identifiers are renamed; matching wait references follow the renaming."},
        {"id": "invariants:2c82a0954e1a", "description": "Known intention families follow the declared or engine capacity family; unknown families default to user when omitted."},
        {"id": "invariants:bdc52bdfaf49", "description": "The repairs are returned as transit values. No Matter is read or written and no inference is made."},
    )
    async def test_identifiers_families_and_references_are_normalized(self):
        before = self.engine.snapshot()
        self.engine.observations.clear()
        result = await self.normalize({
            "intentions": [
                {"id": "old", "target_capacity": "/root/tools/run", "target_type": "matter", "parameters": {}, "await_response": True},
                {"target_capacity": "/root/matter.read", "parameters": {}, "await_response": False},
                {"target_capacity": "/root/tools/unknown", "parameters": {}, "await_response": False},
            ],
            "wait_group": {"expected": [{"type": "intention", "ref": "old"}]},
        }, {"known_capacities": [{"ref": "/root/tools/run", "target_type": "user"}]}, ["old", "i1"])
        self.assertEqual([(i["id"], i["target_type"]) for i in result["output"]["intentions"]],
                         [("old_2", "user"), ("i2", "matter"), ("i3", "user")])
        self.assertEqual(result["output"]["wait_group"]["expected"], [{"type": "intention", "ref": "old_2"}])
        self.assertEqual([repair["kind"] for repair in result["repairs"]], ["id_renamed", "family_corrected"])
        self.assertEqual(self.engine.snapshot(), before)
        self.assertEqual([o["capacity_ref"] for o in self.engine.observations if o["kind"] == "capacity_call"], [self.CAPACITY_REF])
        self.assertFalse(any(o["kind"].startswith("matter_") for o in self.engine.observations))

    @covers({"id": "invariants:1bbc0c8751d5", "description": "A non-object output is passed through unchanged for validation."})
    async def test_non_object_is_unchanged(self):
        self.assertEqual(await self.normalize("raw text"), {"output": "raw text", "repairs": []})

    @covers({"id": "invariants:63b26884b0f5", "description": "A succession with a non-empty summary takes precedence over concurrent work; an empty succession is dropped when other work exists."})
    async def test_succession_is_exclusive_with_work(self):
        work = {"messages": [{"to": "user:1", "kind": "user", "content": "work"}]}
        for summary, expected in [("summary", {"succession": {"summary": "summary"}}), ("", work)]:
            result = await self.normalize({**work, "succession": {"summary": summary}})
            self.assertEqual(result["output"], expected)
            self.assertEqual(result["repairs"][0]["kind"], "succession_alone")

    @covers({"id": "invariants:d2558492911c", "description": "A wait for a launched task is a wait for its launch intention; unknown intention references and empty wait groups without awaited intentions are dropped."})
    async def test_wait_references_are_reconciled(self):
        launch = {"id": "launch", "target_capacity": "/root/agentic/runtime/pilot.launch", "parameters": {"continuity_id": "child", "parent_id": "parent", "message": "task"}, "await_response": False}
        result = await self.normalize({"intentions": [launch], "wait_group": {"expected": [
            {"type": "continuity", "ref": "child"}, {"type": "intention", "ref": "ghost"},
        ]}})
        self.assertTrue(result["output"]["intentions"][0]["await_response"])
        self.assertEqual(result["output"]["wait_group"]["expected"], [])
        self.assertEqual([repair["kind"] for repair in result["repairs"]], ["continuity_wait_is_the_launch", "expected_dropped"])
        result = await self.normalize({"intentions": [{**launch, "parameters": {}}], "wait_group": {"expected": [{"type": "intention", "ref": "ghost"}]}})
        self.assertNotIn("wait_group", result["output"])
        self.assertEqual(result["repairs"][-1]["kind"], "empty_wait_group_dropped")
