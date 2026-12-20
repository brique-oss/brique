"""The cognitive vocabulary of the world given to a pilot (agentic/runtime/document/cognitive_vocabulary.md): collected once per effective
activation, before the activity, and carried by the system text of each of its inferences.

A mixin of PilotActivateContract (test_pilot_activate.py): its tests count for the contract of pilot.activate.
"""
import asyncio
import json

from .harness import covers
from substrate import liveness
from substrate.errors import EngineError, NotFound, Refused
import pilot_activate

TEXT = {"type": "string"}
MESSAGES_SCHEMA = {"type": "object", "additionalProperties": False, "required": ["messages"], "properties": {"messages": {"type": "array", "items": {
    "type": "object", "additionalProperties": False, "required": ["to", "kind", "content"], "properties": {"to": TEXT, "kind": TEXT, "content": TEXT}}}}}
COGNITION = {"reasoning": {"method": ["deduction", "constraint_resolution"]}, "planning": {"method": ["strategic_decomposition"]}}


def _say(text="done"):
    return {"response": {"output": {"format": "json", "content": {"messages": [{"to": "user:1", "kind": "user", "content": text}]}}}}


def _intend(*intentions):
    return {"response": {"output": {"format": "json", "content": {"intentions": list(intentions)}}}}


class CognitiveScenarios:

    def collections(self):
        return self.e.calls.count(pilot_activate.VOCABULARY_QUERY)

    def systems(self):
        return [r["messages"][0]["content"] for r in self.requests]

    @covers("The cognitive vocabulary of the world (vocabulary.query, axis objective, path cognition) is collected by the runtime once per effective activation",
            "Every inference of a pilot_definition carries the snapshot in its system text")
    async def test_an_activation_collects_the_vocabulary_once_and_every_inference_carries_it(self):
        self.e.cognitive_vocabulary = COGNITION
        self.script = [_intend({"id": f"i{n}", "target_capacity": "/root/tools/echo", "parameters": {"n": n}, "await_response": True})
                       for n in range(9)] + [_say()]                                      # each answer resumes the chain: ten inferences
        await self.activate()
        self.assertEqual(len(self.requests), 10)                                          # ten inferences
        self.assertEqual(self.collections(), 1)                                           # one collection
        section = pilot_activate.cognitive_section(COGNITION, None)
        self.assertEqual(section, "## Cognitive vocabulary\nSemantic paths and values present under objective.cognition:\n"
                         + json.dumps(COGNITION, ensure_ascii=False, sort_keys=True))
        self.assertTrue(all(s.endswith(section) for s in self.systems()))                 # last of the stable system text, the same each time
        self.assertEqual(pilot_activate.cognitive_section(json.loads(json.dumps(COGNITION)), None), section)   # same data, same text
        journal = json.dumps(self.w.journal("c1"))
        self.assertNotIn("strategic_decomposition", journal)                              # never persisted: neither journal nor Matter
        self.assertNotIn("strategic_decomposition", json.dumps(self.e.matters))

    async def test_a_wake_that_acquires_nothing_collects_nothing(self):
        self.w.runtime("c1", "running", "R1", None)
        liveness.mark_live("c1", "R1")
        self.addCleanup(liveness.drop_live, "c1", "R1")
        out = await self.call(continuity_id="c1", wake=True)
        self.assertEqual((out["status"], self.collections()), ("running", 0))

    async def test_the_next_activation_sees_a_world_enriched_since(self):
        self.e.cognitive_error = NotFound("not found")                                  # an absence as the engine says it to a wrapper: no reason
        await self.activate()
        self.assertTrue(self.systems()[-1].endswith("objective.cognition:\n{}"))          # nothing qualified yet: empty, said so
        self.assertNotIn("cognitive_vocabulary_unavailable", json.dumps(self.w.journal("c1")))
        self.e.cognitive_error = None
        self.e.cognitive_vocabulary = {"reasoning": {"method": ["constraint_resolution"]}}
        await self.p.call_capacity("/root/agentic/mailbox/mailbox.send", {"continuity_id": "c1", "message": {"id": "m2", "kind": "user", "from": "user:1",
                                                                                                   "content": "again"}, "wake": False})
        await self.activate()
        self.assertEqual(self.collections(), 2)
        self.assertIn('"constraint_resolution"', self.systems()[-1])

    @covers("An absent objective.cognition branch is an empty vocabulary")
    async def test_an_unreadable_vocabulary_is_said_unknown_and_the_activity_goes_on(self):
        for error, reason in ((EngineError("unavailable", "busy", "projection busy"), "busy"),
                              (Refused("not authorized", details={"reason": "capability_denied"}), "refused")):
            with self.subTest(reason=reason):
                await self.asyncSetUp()
                self.e.cognitive_error = error
                await self.activate()
                self.assertIn(f"could not be read for this activation ({reason}): they are unknown, not absent.", self.systems()[0])
                events = [m["content"] for m in self.w.journal("c1") if m["kind"] == "event"]
                said = [e for e in events if e.get("event") == "cognitive_vocabulary_unavailable"]
                self.assertEqual([(e["reason"], bool(e["message"])) for e in said], [(reason, True)])
                self.assertTrue(any(m["kind"] == "pilot" for m in self.w.journal("c1")))   # the pilot still answered

    @covers("A Capacity pilot neither collects nor receives the cognitive vocabulary")
    async def test_a_capacity_pilot_neither_collects_nor_receives_the_vocabulary(self):
        self.e.cognitive_vocabulary = COGNITION

        async def plan(port, params):
            await port.call_capacity("/root/agentic/cognition/pilot.infer", {
                "continuity_id": params["continuity_id"], "run_id": params["run_id"], "step": "alone", "instructions": "Answer alone.",
                "output_schema": MESSAGES_SCHEMA, "model": {"provider": "test", "model": "m"}})
            return {"messages": [{"to": "user:1", "kind": "user", "content": "done"}]}
        self.capacity_pilot(plan)
        await self.activate()
        self.assertEqual(self.collections(), 0)                                           # a deterministic workflow: nothing to collect
        self.assertEqual(len(self.requests), 1)                                           # the plan's own inference, which succeeded
        self.assertEqual([m["content"]["content"] for m in self.w.journal("c1") if m["kind"] == "pilot"], ["done"])
        self.assertFalse(any("Cognitive vocabulary" in json.dumps(r) for r in self.requests))

    async def test_a_capacity_pilot_that_gives_way_to_a_pilot_definition_collects_once_then(self):
        from .harness import PILOT_ID, entry, message
        self.e.cognitive_vocabulary = COGNITION

        async def plan(port, params):
            return {"messages": [{"to": "user:1", "kind": "user", "content": "plan"}]}
        self.capacity_pilot(plan)
        self.w.full("c1", messages=[message(1, "ctl", kind="control", content={"action": "set_pilot", "pilot_ref": {"context": "/root/agentic", "matter_id": PILOT_ID}}),
                                    message(2, "m1", content="hello")],
                    entries=[entry("ctl", priority="control"), entry("m1")])
        state = self.w.state("continuity_c1")
        state["pilot_ref"] = {"context": "/root/shop", "capacity": "plan"}
        self.e.matters["continuity_c1"]["data"] = state
        await self.activate()
        self.assertEqual(self.collections(), 1)                                           # collected when the pilot_definition took over
        self.assertTrue(self.requests and all(s.endswith(pilot_activate.cognitive_section(COGNITION, None)) for s in self.systems()))
