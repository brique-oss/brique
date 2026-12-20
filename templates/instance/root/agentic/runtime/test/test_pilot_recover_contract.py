from __future__ import annotations

import asyncio
import unittest
import uuid

from capacity_validation import RealEngine, covers


class PilotRecoverDslContract(unittest.IsolatedAsyncioTestCase):
    CAPACITY_REF = "/root/agentic/runtime/pilot.recover"
    CONTEXT = "/root/agentic"

    def continuity_id(self, suffix: str) -> str:
        return f"validation_recover_{uuid.uuid4().hex[:10]}_{suffix}"

    async def create(self, engine: RealEngine, continuity_id: str) -> None:
        await engine.call_capacity("/root/agentic/continuity/continuity.create", {
            "continuity_id": continuity_id,
            "pilot_ref": {"context": "/root/atelier/validation_agentic/scenarios", "capacity": "tiny_word"},
            "initial_intention": "contract recovery fixture",
        })

    async def strand(self, engine: RealEngine, continuity_id: str) -> None:
        view = await engine.matter_read(f"runtime_{continuity_id}", self.CONTEXT)
        state = dict(view.content)
        state.update(status="running", run_id=f"dead_{continuity_id}", current_message_id=None)
        await engine.matter_write(
            f"runtime_{continuity_id}", content=state,
            expected_revision=view.revision, context=self.CONTEXT,
        )

    async def delete(self, engine: RealEngine, continuity_id: str) -> None:
        await engine.call_capacity_response(
            "/root/agentic/continuity/continuity.delete", {"continuity_id": continuity_id, "cascade": True},
        )

    async def wait_idle(self, engine: RealEngine, continuity_id: str):
        for _ in range(100):
            runtime = await engine.matter_read(f"runtime_{continuity_id}", self.CONTEXT)
            if runtime.content["status"] == "idle":
                return runtime
            await asyncio.sleep(0.02)
        self.fail(f"continuity {continuity_id} did not become idle after its fire-and-forget wake")

    @covers(
        {"id": "morphing:50880e060c29", "description": "A set of continuities, some of which lost their run, becomes the list of those that were woken."},
        {"id": "invariants:17945448c4f4", "description": "Nothing is woken unless this capacity is called: there is no start-up hook and no periodic pass."},
        {"id": "invariants:b82bbab87e57", "description": "Which continuities are woken is decided by continuity.stranded alone; this capacity decides nothing."},
        {"id": "invariants:6d2937b28105", "description": "Waking is pilot.activate with wake true: no message is created and no intention is replayed."},
        {"id": "invariants:43a93ddc1b02", "description": "When continuity_ids is given, only these continuities are examined."},
        {"id": "success:c832fd6a3ddb", "description": "woken lists the continuities that were woken, in the order of the Structure."},
    )
    async def test_wakes_only_selected_stranded_continuities_in_structure_order(self):
        engine = RealEngine()
        first, second, excluded = [self.continuity_id(name) for name in ("first", "second", "excluded")]
        created = []
        try:
            for continuity_id in (first, second, excluded):
                await self.create(engine, continuity_id)
                created.append(continuity_id)
                await self.strand(engine, continuity_id)
            before = {}
            for continuity_id in created:
                stat = await engine.call_capacity(
                    "/root/agentic/matter.stat", {"matter_id": f"journal_{continuity_id}"}, to_type="matter",
                )
                before[continuity_id] = stat["total_lines"]

            result = await engine.call_capacity(self.CAPACITY_REF, {"continuity_ids": [second, first]})

            self.assertEqual(result, {"examined": 2, "woken": [first, second], "skipped": []})
            excluded_runtime = await engine.matter_read(f"runtime_{excluded}", self.CONTEXT)
            self.assertEqual((excluded_runtime.content["status"], excluded_runtime.content["run_id"]), ("running", f"dead_{excluded}"))
            for continuity_id in (first, second):
                runtime = await self.wait_idle(engine, continuity_id)
                self.assertEqual((runtime.content["status"], runtime.content["run_id"]), ("idle", None))
                stat = await engine.call_capacity(
                    "/root/agentic/matter.stat", {"matter_id": f"journal_{continuity_id}"}, to_type="matter",
                )
                self.assertEqual(stat["total_lines"], before[continuity_id])
        finally:
            for continuity_id in reversed(created):
                await self.delete(engine, continuity_id)

    @covers(
        {"id": "failure:35620e29fdc0", "description": "Fails if continuity.stranded fails."},
    )
    async def test_stranded_failure_is_propagated(self):
        engine = RealEngine()
        answer = await engine.call_capacity_response(self.CAPACITY_REF, {"continuity_ids": "not-a-list"})
        self.assertEqual(answer["status"], "error")
        self.assertEqual(answer["error"]["code"], "invalid")

    @covers(
        {"id": "failure:e981c0b208ab", "description": "A continuity that cannot be read is skipped and named in skipped; it does not stop the others."},
    )
    async def test_unreadable_continuity_is_skipped_without_stopping_a_stranded_peer(self):
        engine = RealEngine()
        broken, healthy = self.continuity_id("broken"), self.continuity_id("healthy")
        created = []
        try:
            for continuity_id in (broken, healthy):
                await self.create(engine, continuity_id)
                created.append(continuity_id)
                await self.strand(engine, continuity_id)
            await engine.matter_delete(f"runtime_{broken}", context=self.CONTEXT)

            result = await engine.call_capacity(self.CAPACITY_REF, {"continuity_ids": [broken, healthy]})

            self.assertEqual(result["examined"], 2)
            self.assertEqual(result["woken"], [healthy])
            self.assertEqual([item["continuity_id"] for item in result["skipped"]], [broken])
            self.assertTrue(result["skipped"][0]["error"])
        finally:
            for continuity_id in reversed(created):
                await self.delete(engine, continuity_id)


if __name__ == "__main__":
    unittest.main()
