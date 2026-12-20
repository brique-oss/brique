"""Agentic memory through the real engine (agentic_memory.md): memory.memorize, memory.perceive, memory.read and memory.prepare, called from the
test route, on memory Documents of /root/atelier/validation_agentic/scenarios and /root/llm; every Document is deleted at the end."""
import unittest

import json

from .driver import AGENTIC, TEST, DriverError
from .scenarios_base import SKIP, SKIP_REASON, Scenario, awaited, intention, say

LLM = "/root/llm"
INFER = {"ctx_id": "/root/llm", "element_kind": "capacity", "name": "infer"}
NAMES = ((TEST, "it_s99_unit"), (TEST, "it_s99_local"), (LLM, "it_s99_other"))


def candidate(name, context, associations, failure):
    return {"id": name, "context": context, "evocation": f"Evocation of {name}.", "description": f"Description of {name}.",
            "experience": f"Experience of {name}.", "associations": associations, "semantic": {"it_s99": {"failure": failure}}}


@unittest.skipIf(SKIP, SKIP_REASON)
class S99MemoryThroughTheEngine(Scenario):
    PREFIX = "it_s99"

    async def asyncSetUp(self):
        await super().asyncSetUp()
        await self.remove()

    async def asyncTearDown(self):
        await self.remove()
        await super().asyncTearDown()

    async def remove(self):
        for ctx, name in NAMES:
            try:
                await self.d.call(ctx, "edit.delete", "reflexive", {"items": [{"type": "document", "name": name}]})
            except DriverError:
                pass

    async def memorize(self, c):
        return await self.d.call(AGENTIC + "/memory", "memory.memorize", "user", {"candidate": c}, timeout=60)

    async def test_memorize_perceive_read_and_prepare_against_the_engine(self):
        d = self.d
        out = await self.memorize(candidate("it_s99_unit", TEST, [INFER], "unit_mismatch"))
        self.assertEqual((out["state"], out["created"], out["indexed"]), ("ready", True, True))
        await self.memorize(candidate("it_s99_local", TEST, [], "timeout"))
        await self.memorize(candidate("it_s99_other", LLM, [INFER], "timeout"))
        again = await self.memorize(candidate("it_s99_unit", TEST, [INFER], "unit_mismatch"))
        self.assertEqual((again["state"], again["created"]), ("ready", False))                       # the same candidate is confirmed
        with self.assertRaises(DriverError) as conflict:
            await self.memorize(candidate("it_s99_unit", TEST, [], "other"))
        self.assertIn("conflict", str(conflict.exception))

        # the memory is a Document of its Context: its descriptor, its substance next to it
        meaning = await d.call(TEST, "read.meaning", "reflexive", {"input": [{"element_kind": "document", "element_name": "it_s99_unit",
                                                                              "sections": ["brique", "objective"]}]})
        descriptor = meaning["result"][0]["descriptor"]
        self.assertEqual(descriptor["brique"]["file"], "document/it_s99_unit.memory")
        self.assertEqual(descriptor["objective"]["memory"]["associated_element_id"], ["ctx:/root/llm:capacity:infer"])

        # perceived by association across Contexts, by Context, by meaning
        perceived = await d.call(AGENTIC + "/memory", "memory.perceive", "user", {"contexts": [TEST], "elements": [INFER]})
        names = [m["memory"]["name"] for m in perceived["memories"] if m["memory"]["name"].startswith("it_s99")]
        self.assertEqual(names, ["it_s99_unit", "it_s99_other", "it_s99_local"])
        by_meaning = await d.call(AGENTIC + "/memory", "memory.perceive", "user",
                                  {"semantic_filters": [{"path": "objective.memory.meaning.it_s99.failure", "op": "EQ", "value": "timeout"}]})
        self.assertEqual(sorted(m["memory"]["name"] for m in by_meaning["memories"]), ["it_s99_local", "it_s99_other"])

        # read at each depth, the stored value unchanged
        ref = {"ctx_id": TEST, "element_kind": "document", "name": "it_s99_unit"}
        full = await d.call(AGENTIC + "/memory", "memory.read", "user", {"memories": [ref], "depth": "full"})
        self.assertEqual(full["results"][0]["content"], {"evocation": "Evocation of it_s99_unit.", "description": "Description of it_s99_unit.",
                                                         "experience": "Experience of it_s99_unit."})

        # the vocabulary of memory meanings is observed; identities and states are not meanings
        vocabulary = await d.call("/root", "vocabulary.query", "reflexive", {"axis": "objective", "path": "memory"})
        self.assertIn("timeout", vocabulary["vocabulary"]["meaning"]["it_s99"]["failure"])
        self.assertNotIn("ctx:/root/llm:capacity:infer", str(vocabulary["vocabulary"]))

        # a preparation gathers disposition, schemas, vocabulary and existing memories
        prepared = await d.call(AGENTIC + "/memory", "memory.prepare", "user", {"context": TEST, "elements": [INFER]})
        self.assertTrue(prepared["prompt"].startswith("You are preparing to memorize an experience."))
        self.assertIn("evocation", prepared["schema"])
        self.assertIn("it_s99", prepared["vocabulary"])
        self.assertIn("it_s99_unit", [m["memory"]["name"] for m in prepared["memories"]])
        self.assertEqual(prepared["memorize"], {"ref": "/root/agentic/memory/memory.memorize", "target_type": "user"})


ECHO = {"ctx_id": TEST, "element_kind": "capacity", "name": "test.echo"}
MEMORY_PILOT = "it_memory_pilot"
PILOT_DESCRIPTOR = {"brique": {"kind": "matter", "substance_mode": "brique", "substance_type": "text"},
                    "functional": {"format": "json", "schema_ref": "/root/agentic/pilot/schema/pilot_definition_data"},
                    "objective": {"name": MEMORY_PILOT, "type": "pilot_definition",
                                  "description": "Scenario-driven pilot of the integration test, with agentic memory: the fake LLM decides."},
                    "subjective": {}}


@unittest.skipIf(SKIP, SKIP_REASON)
class S100AutomaticEvocation(Scenario):
    """A pilot with a memory section calls test.echo: the memory associated with test.echo is evoked, as one memory_evocation line, before the
    inference that reads the answer of the call."""
    PREFIX = "it_s100"

    async def asyncSetUp(self):
        await super().asyncSetUp()
        await self.remove()

    async def asyncTearDown(self):
        await self.remove()
        await super().asyncTearDown()

    async def remove(self):
        try:
            await self.d.call(TEST, "edit.delete", "reflexive", {"items": [{"type": "document", "name": "it_s100_echo"}]})
        except DriverError:
            pass

    async def test_an_encountered_capacity_evokes_its_memory_before_the_next_inference(self):
        d, cid = self.d, self.PREFIX
        pilot = dict(await d.content(TEST, "it_pilot"), id=MEMORY_PILOT, memory={"automatic_evocation": True})
        if await d.exists(TEST, MEMORY_PILOT):
            await d.write(TEST, MEMORY_PILOT, pilot)
        else:
            await d.call(TEST, "matter.create", "matter", {"matter_id": MEMORY_PILOT, "matter": PILOT_DESCRIPTOR, "payload": json.dumps(pilot)})
        await d.call(AGENTIC + "/memory", "memory.memorize", "user", {"candidate": {
            "id": "it_s100_echo", "context": TEST, "evocation": "test.echo answers at once with what it received.",
            "description": "d", "experience": "x", "associations": [ECHO], "semantic": {"it_s100": {"behaviour": "echo"}}}}, timeout=60)
        await d.reset_world([
            {"when": {"continuity": cid, "stimulus": "active_wait_result"}, "then": {"output": say("echoed")}},
            {"when": {"continuity": cid, "message_id": f"{cid}_m1"},
             "then": {"output": awaited(intention("e1", f"{TEST}/test.echo", {"payload": "hello"}, "user"))}},
        ])
        await d.create(cid, intention="Echo things.", pilot_ref={"context": TEST, "matter_id": MEMORY_PILOT})
        await d.send(cid, f"{cid}_m1", "echo hello")
        await d.quiet(cid, timeout=60)
        journal = await d.journal(cid)
        kinds = [m["kind"] for m in journal]
        evocations = [m for m in journal if m["kind"] == "memory_evocation"]
        self.assertEqual(len(evocations), 1, kinds)
        content = evocations[0]["content"]
        self.assertEqual([m["memory"]["name"] for m in content["memories"]], ["it_s100_echo"])
        self.assertEqual(content["memories"][0]["matched_by"]["elements"], [ECHO])
        response = next(m["seq"] for m in journal if m["kind"] == "capacity_response")
        answer = max(m["seq"] for m in journal if m["kind"] == "pilot")
        self.assertTrue(response < evocations[0]["seq"] < answer, kinds)               # after the encounter, before the inference that answers


if __name__ == "__main__":
    unittest.main()
