from __future__ import annotations

from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class DecisionValidateContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = "/root/agentic/decision/decision.validate"

    def intention(self, identifier="i1", **overrides):
        return {"id": identifier, "target_capacity": "/root/tools/run", "target_type": "user", "parameters": {}, "await_response": True, **overrides}

    async def check_invalid(self, output, used=(), instances=()):
        response = await self.response({"output": output, "used_intention_ids": list(used), "instances": list(instances)})
        self.assertEqual(response["status"], "error", response)
        self.assertEqual(response["error"]["code"], "invalid")
        return response["error"]["message"]

    @covers(
        {"id": "morphing:20b21ac3f501", "description": "A normalized decision becomes one valid executable decision or an explicit invalid request."},
        {"id": "invariants:1157d9ae3a22", "description": "A wait group receives its identifier, received list and waiting status when absent; the default expected items are the awaited intentions of the decision, with their correlations."},
        {"id": "invariants:e78521d08900", "description": "No Matter is read or written, no invocation of a requested intention is made, and no inference is made."},
    )
    async def test_wait_defaults_are_completed_without_effects(self):
        before = self.engine.snapshot()
        self.engine.observations.clear()
        decision = {"intentions": [self.intention(), self.intention("i2", await_response=False)], "wait_group": {"condition": "all"}}
        result = await self.call({"output": decision, "used_intention_ids": [], "instances": []})
        group = result["output"]["wait_group"]
        self.assertTrue(group["id"])
        self.assertEqual((group["received"], group["status"]), ([], "waiting"))
        self.assertEqual(group["expected"], [{"type": "intention", "ref": "i1", "correlation": {"intention_id": "i1"}}])
        self.assertEqual(self.engine.snapshot(), before)
        self.assertEqual([o["capacity_ref"] for o in self.engine.observations if o["kind"] == "capacity_call"], [self.CAPACITY_REF])
        self.assertFalse(any(o["kind"].startswith("matter_") for o in self.engine.observations))

    @covers(
        {"id": "failure:eb9f90b868f5", "description": "A non-object or empty output, or an output that violates the pilot_output schema, is invalid."},
        {"id": "invariants:ae5caa20cd58", "description": "An empty output is invalid."},
    )
    async def test_non_object_empty_and_schema_invalid_outputs(self):
        for value in ("text", {}, {"messages": [{"kind": "invalid"}]}):
            await self.check_invalid(value)

    @covers({"id": "failure:c1c5c7286744", "description": "Duplicate or previously used intention identifiers and more than 32 intentions in one output are invalid."})
    async def test_intention_id_and_count_bounds(self):
        self.assertIn("duplicate intention id", await self.check_invalid({"intentions": [self.intention(), self.intention()]}))
        self.assertIn("already used", await self.check_invalid({"intentions": [self.intention()]}, ["i1"]))
        self.assertIn("at most 32 intentions", await self.check_invalid({"intentions": [self.intention(str(i)) for i in range(33)]}))

    @covers(
        {"id": "failure:83a039e7a769", "description": "Projection requests and successions are exclusive with other work; succession requires a non-empty summary."},
        {"id": "invariants:8fc310c8a9f8", "description": "projection_request is exclusive with intentions and wait_group."},
    )
    async def test_exclusive_decisions(self):
        self.assertIn("projection_request is exclusive", await self.check_invalid({"projection_request": {"mode": "merge"}, "intentions": [self.intention()]}))
        self.assertIn("projection_request is exclusive", await self.check_invalid({"projection_request": {"mode": "merge"}, "wait_group": {"condition": "all", "expected": [{"type": "continuity", "ref": "child"}]}}))
        self.assertIn("succession is exclusive", await self.check_invalid({"succession": {"summary": "summary"}, "intentions": [self.intention()]}))
        self.assertIn("non-empty summary", await self.check_invalid({"succession": {"summary": ""}}))

    @covers(
        {"id": "failure:4bcdb23d0f75", "description": "A wait group with no expected item, an impossible n_of_m condition or a reference to an absent or non-awaited intention is invalid."},
        {"id": "invariants:d037112810fa", "description": "At most one wait_group may be created by one output."},
        {"id": "invariants:d905d792d429", "description": "A wait_group referencing an intention whose await_response is false, or an intention absent from the same output, is invalid."},
    )
    async def test_invalid_waits(self):
        for group, intention, reason in [
            ({"condition": "all"}, self.intention(await_response=False), "at least one expected item"),
            ({"condition": "n_of_m", "n": 2}, self.intention(), "n exceeds"),
            ({"condition": "all", "expected": [{"type": "intention", "ref": "ghost"}]}, self.intention(), "absent"),
            ({"condition": "all", "expected": [{"type": "intention", "ref": "i1"}]}, self.intention(await_response=False), "await_response false"),
        ]:
            self.assertIn(reason, await self.check_invalid({"intentions": [intention], "wait_group": group}))
        await self.check_invalid({"intentions": [self.intention()], "wait_group": [{"condition": "all"}, {"condition": "any"}]})

    @covers(
        {"id": "failure:3be5e3bee6f3", "description": "An intention must have a boolean await_response, an absolute target_capacity, an admissible target_type and a local or declared remote instance."},
        {"id": "invariants:2fdae61785f3", "description": "instance, when present, is local or the address of one of the remote_instances of the pilot_definition (a Capacity pilot: local only); anything else is invalid, before any effect."},
    )
    async def test_invalid_intention_routing(self):
        for details in ({"await_response": "yes"}, {"target_capacity": "relative"}, {"target_type": "unknown"}, {"instance": "@ext_peer"}):
            await self.check_invalid({"intentions": [self.intention(**details)]})
        result = await self.call({"output": {"intentions": [self.intention(instance="@ext_peer")]}, "used_intention_ids": [], "instances": ["@ext_peer"]})
        self.assertEqual(result["output"]["intentions"][0]["instance"], "@ext_peer")

    @covers({"id": "invariants:8895b0ec88cf", "description": "target_capacity is an absolute reference /root/...: an @ext_ address there is invalid, the instance is only ever stated by the field instance."})
    async def test_target_capacity_must_be_an_absolute_root_address(self):
        for target in ("relative", "/other/context/do", "/root", "/root/", "@ext_peer:/root/example/do"):
            with self.subTest(target=target):
                self.assertIn("absolute reference under /root/", await self.check_invalid({"intentions": [self.intention(target_capacity=target)]}, instances=["@ext_peer"]))
        for target in ("/root/meaning.query", "/root/agentic/runtime/pilot.launch"):
            result = await self.call({"output": {"intentions": [self.intention(target_capacity=target)]}, "used_intention_ids": [], "instances": []})
            self.assertEqual(result["output"]["intentions"][0]["target_capacity"], target)
