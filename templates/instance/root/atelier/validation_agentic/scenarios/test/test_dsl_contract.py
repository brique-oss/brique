from __future__ import annotations

import copy
import json
import unittest
import uuid

from capacity_validation import RealEngine, covers


class FetchOrdersDslContract(unittest.IsolatedAsyncioTestCase):
    @covers(
        {"id": "morphing:ad4e363368f5", "description": "A list of order identifiers becomes the list of their records."},
        {"id": "invariants:8c5b57330f9c", "description": "Each order is looked up deterministically; nothing is recorded in any continuity."},
        capacity="/root/atelier/validation_agentic/scenarios/investigate_orders.fetch_orders",
    )
    @covers(
        {"id": "morphing:ad4e363368f5", "description": "A list of order identifiers becomes the list of their records."},
        {"id": "invariants:8c5b57330f9c", "description": "Each order is looked up deterministically; nothing is recorded in any continuity."},
        capacity="/root/atelier/validation_agentic/scenarios/investigate_orders_real.fetch_orders",
    )
    async def test_real_engine_executes_each_lookup_in_input_order(self) -> None:
        engine = RealEngine()
        params = {"order_ids": ["A100", "A200"]}
        for capacity in (
            "/root/atelier/validation_agentic/scenarios/investigate_orders.fetch_orders",
            "/root/atelier/validation_agentic/scenarios/investigate_orders_real.fetch_orders",
        ):
            result = await engine.call_capacity(capacity, params)
            self.assertEqual([item["order"]["order_id"] for item in result["items"]], ["A100", "A200"])
            self.assertEqual([item["order"]["status"] for item in result["items"]], ["shipped", "delivered"])


class ReviewOrdersDslContract(unittest.IsolatedAsyncioTestCase):
    TEST_CONTEXT = "/root/atelier/validation_agentic/scenarios"

    async def restore(self, engine: RealEngine, matter_id: str, content):
        current = await engine.matter_read(matter_id, self.TEST_CONTEXT)
        await engine.matter_write(
            matter_id, content=content, expected_revision=current.revision, context=self.TEST_CONTEXT,
        )

    @covers(
        {"id": "morphing:c173913f0436", "description": "A message naming a customer becomes a pilot_output carrying a summary of the customer's open orders."},
        {"id": "invariants:4391a15ffaa2", "description": "Looking up the customer and the orders is deterministic and leaves no trace in the continuity."},
        {"id": "invariants:d70184a7fafd", "description": "Each order is analysed by one prompt and the summary by one prompt: all of them go through pilot.infer."},
        capacity="/root/atelier/validation_agentic/scenarios/review_orders",
    )
    @covers(
        {"id": "morphing:61286b933be9", "description": "A list of order identifiers becomes the list of their analyses."},
        {"id": "invariants:e40e282dff0b", "description": "Each order is looked up deterministically and analysed by exactly one prompt through pilot.infer."},
        capacity="/root/atelier/validation_agentic/scenarios/review_orders.analyse_all",
    )
    async def test_real_engine_runs_deterministic_lookups_and_one_inference_per_step(self):
        engine = RealEngine()
        continuity_id = f"validation_review_{uuid.uuid4().hex[:10]}"
        originals = {}
        for matter_id in ("llm_script", "llm_calls", "tool_calls"):
            originals[matter_id] = copy.deepcopy((await engine.matter_read(matter_id, self.TEST_CONTEXT)).content)
        rules = [
            {"when": {"step": "analyse", "prompt_contains": "A100"}, "then": {"output": {"verdict": "ok", "why": "shipped, on time"}}},
            {"when": {"step": "analyse", "prompt_contains": "A300"}, "then": {"output": {"verdict": "risk", "why": "held at customs"}}},
            {"when": {"step": "summary"}, "then": {"output": {"summary": "A100 is on time, A300 is at risk (customs)."}}},
        ]
        await self.restore(engine, "llm_script", {"rules": rules})
        await self.restore(engine, "llm_calls", {"calls": []})
        await self.restore(engine, "tool_calls", {"calls": []})
        try:
            result = await engine.call_capacity("/root/agentic/runtime/pilot.launch", {
                "continuity_id": continuity_id,
                "pilot_ref": {"context": self.TEST_CONTEXT, "capacity": "review_orders"},
                "initial_intention": "Review the open orders.",
                "message": {"id": f"{continuity_id}_message", "content": {"customer_id": "C1"}},
                "wait": True,
            }, timeout_s=30)
            self.assertTrue(result["treated"])

            journal_payload = await engine.call_capacity(
                "/root/agentic/matter.read",
                {"matter_id": f"journal_{continuity_id}", "read_mode": "data"},
                to_type="matter",
            )
            journal = [json.loads(line) for line in journal_payload["data"]["bytes"].splitlines() if line.strip()]
            prompts = [line for line in journal if line["kind"] == "prompt"]
            completions = [line for line in journal if line["kind"] == "completion"]
            self.assertEqual(sorted(line["content"]["step"] for line in prompts), ["analyse", "analyse", "summary"])
            self.assertEqual(len(completions), 3)
            positions = {line["id"]: index for index, line in enumerate(journal)}
            self.assertTrue(all(positions[line["correlation"]["causation_id"]] < positions[line["id"]] for line in completions))
            self.assertEqual(
                [line["content"]["content"] for line in journal if line["kind"] == "pilot"],
                ["A100 is on time, A300 is at risk (customs)."],
            )
            self.assertNotIn("capacity_intention", [line["kind"] for line in journal])
            calls = (await engine.matter_read("tool_calls", self.TEST_CONTEXT)).content["calls"]
            self.assertEqual(sum(call["tool"] == "world.get_customer" for call in calls), 1)
            self.assertEqual(sum(call["tool"] == "world.get_order" for call in calls), 2)
            self.assertEqual(len((await engine.matter_read("llm_calls", self.TEST_CONTEXT)).content["calls"]), 3)
        finally:
            await engine.call_capacity_response(
                "/root/agentic/continuity/continuity.delete", {"continuity_id": continuity_id, "cascade": True},
            )
            for matter_id, content in originals.items():
                await self.restore(engine, matter_id, content)


class InvestigateOrdersDslContract(unittest.IsolatedAsyncioTestCase):
    TEST_CONTEXT = "/root/atelier/validation_agentic/scenarios"

    async def restore(self, engine: RealEngine, matter_id: str, content):
        current = await engine.matter_read(matter_id, self.TEST_CONTEXT)
        await engine.matter_write(
            matter_id, content=content, expected_revision=current.revision, context=self.TEST_CONTEXT,
        )

    @covers(
        {"id": "morphing:5261c040cb0e", "description": "A message naming a customer becomes an answer built from a lookup, a triage prompt, a sub-continuity investigation and a concluding prompt."},
        {"id": "invariants:049b327d80c3", "description": "Lookups and the opening of the sub-continuity are deterministic actions and leave no trace in the continuity."},
        {"id": "invariants:20b2d24b4efc", "description": "Each prompt goes through pilot.infer, and its input is built from what the previous steps returned."},
        capacity="/root/atelier/validation_agentic/scenarios/investigate_orders",
    )
    async def test_real_engine_chains_lookups_prompts_and_child_continuity(self):
        engine = RealEngine()
        continuity_id = f"validation_investigate_{uuid.uuid4().hex[:8]}"
        child_id = f"{continuity_id}_child"
        originals = {}
        for matter_id in ("llm_script", "llm_calls", "tool_calls"):
            originals[matter_id] = copy.deepcopy((await engine.matter_read(matter_id, self.TEST_CONTEXT)).content)
        rules = [
            {"when": {"continuity": continuity_id, "step": "triage"}, "then": {"output": {"order_id": "A300"}}},
            {
                "when": {"continuity": child_id, "stimulus": "none"},
                "then": {
                    "output": {
                        "intentions": [{
                            "id": "lookup_customs",
                            "target_capacity": "/root/atelier/validation_agentic/scenarios/test.echo",
                            "parameters": {"payload": "checking the customs file"},
                            "await_response": True,
                        }],
                        "wait_group": {
                            "condition": "all",
                            "expected": [{"type": "intention", "ref": "lookup_customs"}],
                        },
                    }
                },
            },
            {
                "when": {"continuity": child_id, "stimulus": "active_wait_result"},
                "then": {"output": {"messages": [{
                    "to": "user:1",
                    "kind": "user",
                    "content": "order A300 is blocked at customs since Monday",
                }]}},
            },
            {
                "when": {"continuity": continuity_id, "step": "conclude"},
                "then": {"output": {"answer": "A300 is held at customs: expect a delay."}},
            },
        ]
        await self.restore(engine, "llm_script", {"rules": rules})
        await self.restore(engine, "llm_calls", {"calls": []})
        await self.restore(engine, "tool_calls", {"calls": []})
        try:
            result = await engine.call_capacity("/root/agentic/runtime/pilot.launch", {
                "continuity_id": continuity_id,
                "pilot_ref": {"context": self.TEST_CONTEXT, "capacity": "investigate_orders"},
                "initial_intention": "Investigate the customer's orders.",
                "message": {
                    "id": f"{continuity_id}_message",
                    "content": {
                        "customer_id": "C1",
                        "child_id": child_id,
                        "child_message_id": f"{child_id}_message",
                    },
                },
                "wait": True,
            }, timeout_s=30)
            self.assertTrue(result["treated"])

            parent_payload = await engine.call_capacity(
                "/root/agentic/matter.read",
                {"matter_id": f"journal_{continuity_id}", "read_mode": "data"},
                to_type="matter",
            )
            parent = [json.loads(line) for line in parent_payload["data"]["bytes"].splitlines() if line.strip()]
            self.assertEqual(
                [line["kind"] for line in parent if line["kind"] != "framework"],
                ["user", "prompt", "completion", "prompt", "completion", "pilot"],
            )
            self.assertEqual(
                [line["content"]["step"] for line in parent if line["kind"] == "prompt"],
                ["triage", "conclude"],
            )
            self.assertEqual(
                [line["content"]["content"] for line in parent if line["kind"] == "pilot"],
                ["A300 is held at customs: expect a delay."],
            )

            child_payload = await engine.call_capacity(
                "/root/agentic/matter.read",
                {"matter_id": f"journal_{child_id}", "read_mode": "data"},
                to_type="matter",
            )
            child = [json.loads(line) for line in child_payload["data"]["bytes"].splitlines() if line.strip()]
            self.assertEqual(
                next(line["content"] for line in child if line["kind"] == "user"),
                {"investigate": "A300"},
            )
            self.assertEqual([line["content"]["content"] for line in child if line["kind"] == "pilot"], [
                "order A300 is blocked at customs since Monday",
            ])

            calls = (await engine.matter_read("tool_calls", self.TEST_CONTEXT)).content["calls"]
            self.assertEqual(sum(call["tool"] == "world.get_customer" for call in calls), 1)
            self.assertEqual(sum(call["tool"] == "world.get_order" for call in calls), 2)
            self.assertEqual(sum(call["tool"] == "test.echo" for call in calls), 1)
            llm_calls = (await engine.matter_read("llm_calls", self.TEST_CONTEXT)).content["calls"]
            by_step = {call["step"]: call["system_prompt"] for call in llm_calls if call.get("step")}
            self.assertIn("A300", by_step["triage"])
            self.assertIn("delayed", by_step["triage"])
            self.assertIn("blocked at customs since Monday", by_step["conclude"])
        finally:
            await engine.call_capacity_response(
                "/root/agentic/continuity/continuity.delete", {"continuity_id": continuity_id, "cascade": True},
            )
            for matter_id, content in originals.items():
                await self.restore(engine, matter_id, content)


class DelegateToPlanDslContract(unittest.IsolatedAsyncioTestCase):
    TEST_CONTEXT = "/root/atelier/validation_agentic/scenarios"

    async def restore(self, engine: RealEngine, matter_id: str, content):
        current = await engine.matter_read(matter_id, self.TEST_CONTEXT)
        await engine.matter_write(
            matter_id, content=content, expected_revision=current.revision, context=self.TEST_CONTEXT,
        )

    @covers(
        {"id": "morphing:b6efbe410737", "description": "A message becomes an answer built from the result of a sub-continuity whose pilot is another Capacity."},
        {"id": "invariants:c3f904a1b208", "description": "The sub-continuity is piloted by a Capacity, never by a pilot_definition."},
        {"id": "invariants:2e837a700bd5", "description": "Its result is the input of the wrapping prompt."},
        capacity="/root/atelier/validation_agentic/scenarios/delegate_to_plan",
    )
    async def test_real_engine_delegates_to_capacity_pilot_and_wraps_its_result(self):
        engine = RealEngine()
        continuity_id = f"validation_delegate_{uuid.uuid4().hex[:8]}"
        child_id = f"{continuity_id}_child"
        originals = {}
        for matter_id in ("llm_script", "llm_calls", "tool_calls"):
            originals[matter_id] = copy.deepcopy((await engine.matter_read(matter_id, self.TEST_CONTEXT)).content)
        rules = [
            {"when": {"continuity": child_id, "step": "analyse", "prompt_contains": "A100"}, "then": {"output": {"verdict": "ok", "why": "shipped, on time"}}},
            {"when": {"continuity": child_id, "step": "analyse", "prompt_contains": "A300"}, "then": {"output": {"verdict": "risk", "why": "held at customs"}}},
            {"when": {"continuity": child_id, "step": "summary"}, "then": {"output": {"summary": "A100 on time, A300 at risk (customs)."}}},
            {"when": {"continuity": continuity_id, "step": "wrap"}, "then": {"output": {"answer": "One order is fine; the other is held at customs."}}},
        ]
        await self.restore(engine, "llm_script", {"rules": rules})
        await self.restore(engine, "llm_calls", {"calls": []})
        await self.restore(engine, "tool_calls", {"calls": []})
        try:
            result = await engine.call_capacity("/root/agentic/runtime/pilot.launch", {
                "continuity_id": continuity_id,
                "pilot_ref": {"context": self.TEST_CONTEXT, "capacity": "delegate_to_plan"},
                "initial_intention": "Delegate the review.",
                "message": {
                    "id": f"{continuity_id}_message",
                    "content": {
                        "customer_id": "C1",
                        "child_id": child_id,
                        "child_message_id": f"{child_id}_message",
                    },
                },
                "wait": True,
            }, timeout_s=30)
            self.assertTrue(result["treated"])

            parent_payload = await engine.call_capacity(
                "/root/agentic/matter.read",
                {"matter_id": f"journal_{continuity_id}", "read_mode": "data"},
                to_type="matter",
            )
            parent = [json.loads(line) for line in parent_payload["data"]["bytes"].splitlines() if line.strip()]
            self.assertEqual(
                [line["kind"] for line in parent if line["kind"] != "framework"],
                ["user", "prompt", "completion", "pilot"],
            )
            self.assertEqual(
                [line["content"]["content"] for line in parent if line["kind"] == "pilot"],
                ["One order is fine; the other is held at customs."],
            )

            child_header = (await engine.matter_read(f"continuity_{child_id}", "/root/agentic")).content
            self.assertEqual(child_header["pilot_ref"], {"context": self.TEST_CONTEXT, "capacity": "review_orders"})
            self.assertEqual(child_header["parent_id"], continuity_id)
            child_payload = await engine.call_capacity(
                "/root/agentic/matter.read",
                {"matter_id": f"journal_{child_id}", "read_mode": "data"},
                to_type="matter",
            )
            child = [json.loads(line) for line in child_payload["data"]["bytes"].splitlines() if line.strip()]
            self.assertEqual(
                sorted(line["content"]["step"] for line in child if line["kind"] == "prompt"),
                ["analyse", "analyse", "summary"],
            )
            llm_calls = (await engine.matter_read("llm_calls", self.TEST_CONTEXT)).content["calls"]
            wrap = next(call for call in llm_calls if call.get("step") == "wrap")
            self.assertIn("A100 on time, A300 at risk (customs).", wrap["system_prompt"])
        finally:
            await engine.call_capacity_response(
                "/root/agentic/continuity/continuity.delete", {"continuity_id": continuity_id, "cascade": True},
            )
            for matter_id, content in originals.items():
                await self.restore(engine, matter_id, content)


class PartsProbeDslContract(unittest.IsolatedAsyncioTestCase):
    TEST_CONTEXT = "/root/atelier/validation_agentic/scenarios"

    @covers(
        {"id": "morphing:150c962c7048", "description": "A message carrying prompt texts, prompt Matters, an order, a model and some data becomes a message holding the word the model answers."},
        {"id": "invariants:d6f2578ab621", "description": "Exactly one pilot.infer step; the plan assembles nothing itself: the parts are handed to pilot.infer as they came."},
        capacity="/root/atelier/validation_agentic/scenarios/parts_probe",
    )
    async def test_real_engine_hands_all_prompt_parts_to_one_inference(self):
        engine = RealEngine()
        continuity_id = f"validation_parts_{uuid.uuid4().hex[:8]}"
        matter_id = f"validation_prompt_{uuid.uuid4().hex[:8]}"
        original_script = copy.deepcopy((await engine.matter_read("llm_script", self.TEST_CONTEXT)).content)
        original_calls = copy.deepcopy((await engine.matter_read("llm_calls", self.TEST_CONTEXT)).content)
        script_view = await engine.matter_read("llm_script", self.TEST_CONTEXT)
        await engine.matter_write(
            "llm_script",
            content={"rules": [{
                "when": {"continuity": continuity_id, "step": "probe"},
                "then": {"output": {"word": "ok"}},
            }]},
            expected_revision=script_view.revision,
            context=self.TEST_CONTEXT,
        )
        calls_view = await engine.matter_read("llm_calls", self.TEST_CONTEXT)
        await engine.matter_write(
            "llm_calls", content={"calls": []}, expected_revision=calls_view.revision, context=self.TEST_CONTEXT,
        )
        await engine.matter_create(
            matter_id,
            {
                "brique": {"kind": "matter", "substance_mode": "brique", "substance_type": "json"},
                "functional": {"format": "json"},
                "objective": {"name": matter_id, "description": "Temporary contractual prompt part."},
                "subjective": {},
            },
            {"from": "matter"},
            context=self.TEST_CONTEXT,
        )
        try:
            result = await engine.call_capacity("/root/agentic/runtime/pilot.launch", {
                "continuity_id": continuity_id,
                "pilot_ref": {"context": self.TEST_CONTEXT, "capacity": "parts_probe"},
                "initial_intention": "Probe prompt assembly.",
                "message": {
                    "id": f"{continuity_id}_message",
                    "content": {
                        "texts": ["FIRST", {"from": "message"}],
                        "matters": [f"{self.TEST_CONTEXT}/{matter_id}"],
                        "order": "parts_first",
                        "model": {"provider": "fake", "model": "scripted", "parameters": {"max_output_tokens": 50}},
                        "framework": False,
                    },
                },
                "wait": True,
            }, timeout_s=30)
            self.assertTrue(result["treated"])

            journal_payload = await engine.call_capacity(
                "/root/agentic/matter.read",
                {"matter_id": f"journal_{continuity_id}", "read_mode": "data"},
                to_type="matter",
            )
            journal = [json.loads(line) for line in journal_payload["data"]["bytes"].splitlines() if line.strip()]
            self.assertEqual(
                [line["kind"] for line in journal if line["kind"] != "framework"],
                ["user", "prompt", "completion", "pilot"],
            )
            self.assertEqual([line["content"]["content"] for line in journal if line["kind"] == "pilot"], ["ok"])
            calls = (await engine.matter_read("llm_calls", self.TEST_CONTEXT)).content["calls"]
            mine = [call for call in calls if call.get("continuity") == continuity_id and call.get("step") == "probe"]
            self.assertEqual(len(mine), 1)
            prompt = mine[0]["system_prompt"]
            self.assertLess(prompt.index("FIRST"), prompt.index("message"))
            self.assertLess(prompt.index("message"), prompt.index("matter"))
        finally:
            await engine.call_capacity_response(
                "/root/agentic/continuity/continuity.delete", {"continuity_id": continuity_id, "cascade": True},
            )
            await engine.matter_delete(matter_id, self.TEST_CONTEXT)
            for existing_id, content in (("llm_script", original_script), ("llm_calls", original_calls)):
                current = await engine.matter_read(existing_id, self.TEST_CONTEXT)
                await engine.matter_write(
                    existing_id, content=content, expected_revision=current.revision, context=self.TEST_CONTEXT,
                )


if __name__ == "__main__":
    unittest.main()
