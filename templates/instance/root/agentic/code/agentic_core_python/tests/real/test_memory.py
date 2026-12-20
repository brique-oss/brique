"""Agentic memory with a real model, the plumbing of automatic evocation (agentic_memory.md part V): a memory associated with a Capacity and a
Matter of /root/atelier/validation_agentic/scenarios is evoked to a pilot that encounters either of them, as one memory_evocation line between the encounter and the
inference that follows it. The memory is laid down by memory.memorize itself; what is tested is that the encounter evokes it, not whether the
model would have looked for it on its own.

Run with BRIQUE_REAL_LLM=1 (Haiku through the recorded provider). Judged on the journal: the line, its memory, the element it matched, its place.
The memory and the continuities are deleted at the end.
"""
import json
import unittest
import uuid

from ..integration.driver import TEST
from .harness import REAL, SKIP_REASON, RealDriver

AGENTIC = "/root/agentic"
PILOT_ID = "real_memory_pilot"
ORDER = {"ctx_id": TEST, "element_kind": "capacity", "name": "world.get_order"}
ADVICE = {"ctx_id": TEST, "element_kind": "matter", "name": "weather_advice_prompt"}
MEMORY = "real_memory_order_note"
PILOT = {
    "id": PILOT_ID,
    "prompt": "You assist the team of a small shop. Use the capacities you know to answer; answer the person in one or two short sentences.",
    "model": {"provider": "recorded", "model": "claude-haiku-4-5-20251001"},
    "parameters": {"max_output_tokens": 1024, "temperature": 0, "upstream_provider": "anthropic"},
    "default_projection": {"exclude_kinds": ["projection"], "budget": 400000},
    "known_capacities": [
        {"ref": f"{TEST}/world.get_order", "description": "Returns the order record for an order identifier such as A100. Parameters { order_id }."},
        {"ref": f"{TEST}/matter.read", "target_type": "matter",
         "description": "Reads a Matter of /root/atelier/validation_agentic/scenarios. Parameters { matter_id, read_mode: data }."},
    ],
    "rules": [],
    "limits": {"max_inferences_per_message": 6, "context_tokens": 200000},
    "memory": {"automatic_evocation": True},
}
DESCRIPTOR = {"brique": {"kind": "matter", "substance_mode": "brique", "substance_type": "text"},
              "functional": {"format": "json", "schema_ref": "/root/agentic/pilot/schema/pilot_definition_data"},
              "objective": {"name": PILOT_ID, "type": "pilot_definition",
                            "description": "Pilot of the real memory test: encounters a Capacity and a Matter that a memory is associated with."},
              "subjective": {}}
CANDIDATE = {"id": MEMORY, "context": TEST, "evocation": "Order records of world.get_order give amounts in cents, not euros.",
             "description": "The amounts that world.get_order returns are in cents; divide by 100 to speak in euros.",
             "experience": "A pilot once announced 1200 euros for an order of 12 euros: the record holds cents.",
             "associations": [ORDER, ADVICE], "semantic": {"real_memory": {"unit": "cents"}}}


def field(m, key):
    return m["content"].get(key) if isinstance(m.get("content"), dict) else None


def evocations(journal):
    return [m for m in journal if m["kind"] == "memory_evocation"]


@unittest.skipUnless(REAL, SKIP_REASON)
class AutomaticEvocationWithARealModel(unittest.IsolatedAsyncioTestCase):

    async def asyncSetUp(self):
        self.d = await RealDriver().__aenter__()
        self.addAsyncCleanup(self.d.__aexit__)
        await self.d.reset_world()
        if not await self.d.exists(TEST, PILOT_ID):
            await self.d.call(TEST, "matter.create", "matter", {"matter_id": PILOT_ID, "matter": DESCRIPTOR, "payload": json.dumps(PILOT)})
        else:
            await self.d.write(TEST, PILOT_ID, PILOT)
        await self.remove()
        out = await self.d.call(AGENTIC + "/memory", "memory.memorize", "user", {"candidate": CANDIDATE}, timeout=60)
        self.assertEqual(out["state"], "ready", out)
        self.run_id = uuid.uuid4().hex[:8]

    async def asyncTearDown(self):
        try:
            await self.d.cleanup()
            await self.remove()
        finally:
            await self.d.__aexit__()

    async def remove(self):
        try:
            await self.d.call(TEST, "edit.delete", "reflexive", {"items": [{"type": "document", "name": MEMORY}]})
        except Exception:
            pass

    async def encounter(self, ask, target):
        """A new continuity is asked something that makes it encounter `target`; its journal is returned once it is at rest."""
        cid = f"real_memory_{self.run_id}_{target.rsplit('/', 1)[-1].replace('.', '_')}"
        await self.d.create(cid, intention="Answer the shop team.", pilot_ref={"context": TEST, "matter_id": PILOT_ID})
        await self.d.send(cid, "m1", ask)
        await self.d.quiet(cid, timeout=240)
        journal = await self.d.journal(cid)
        called = [m for m in journal if m["kind"] == "capacity_intention" and field(m, "target_capacity") == target]
        self.assertTrue(called, [(m["kind"], field(m, "target_capacity")) for m in journal])
        return journal, called[0]["seq"]

    def assert_evoked(self, journal, encounter_seq, element):
        lines = evocations(journal)
        self.assertEqual(len(lines), 1, [m["kind"] for m in journal])
        memories = lines[0]["content"]["memories"]
        self.assertEqual([m["memory"]["name"] for m in memories], [MEMORY])
        self.assertIn(element, memories[0]["matched_by"]["elements"])
        answers = [m["seq"] for m in journal if m["kind"] == "pilot"]
        self.assertTrue(encounter_seq < lines[0]["seq"] < max(answers))          # after the encounter, before the inference that answers
        inferences = [m["seq"] for m in journal if m["kind"] == "event" and field(m, "event") == "inference_measured"]
        self.assertTrue(any(seq > lines[0]["seq"] for seq in inferences))       # an inference ran with the evocation in its view

    async def test_calling_the_associated_capacity_evokes_the_memory(self):
        journal, seq = await self.encounter("What is the status of order A100?", f"{TEST}/world.get_order")
        self.assert_evoked(journal, seq, ORDER)

    async def test_reading_the_associated_matter_evokes_the_memory(self):
        journal, seq = await self.encounter("Read the Matter weather_advice_prompt and tell me its first word.", f"{TEST}/matter.read")
        self.assert_evoked(journal, seq, ADVICE)


WRONG = "real_memory_c1_carrier"
WRONG_CANDIDATE = {"id": WRONG, "context": TEST, "evocation": "Orders of customer C1 are shipped with the carrier PostRapide.",
                   "description": "A past check found that the orders of customer C1 leave with PostRapide.",
                   "experience": "While answering the shop team about customer C1, the orders were seen leaving with PostRapide.",
                   "associations": [ORDER], "semantic": {"real_memory": {"topic": "carrier"}}}
RELATION_PATHS = ("objective.memory.revises_memory_id", "objective.memory.contradicts_memory_id", "objective.memory.complements_memory_id")


@unittest.skipUnless(REAL, SKIP_REASON)
class RevisionWithARealModel(unittest.IsolatedAsyncioTestCase):
    """A real model meets a fact that contradicts what a memory holds, and adapts the memory as section 91 says: a new memory that names the
    old one (revises or contradicts), the old one unchanged. Judged on the descriptors, never on the wording."""

    async def asyncSetUp(self):
        self.d = await RealDriver().__aenter__()
        self.addAsyncCleanup(self.d.__aexit__)
        await self.d.reset_world()
        pilot = dict(PILOT, limits={"max_inferences_per_message": 14, "context_tokens": 200000})
        if not await self.d.exists(TEST, PILOT_ID):
            await self.d.call(TEST, "matter.create", "matter", {"matter_id": PILOT_ID, "matter": DESCRIPTOR, "payload": json.dumps(pilot)})
        else:
            await self.d.write(TEST, PILOT_ID, pilot)
        await self.remove()
        out = await self.d.call(AGENTIC + "/memory", "memory.memorize", "user", {"candidate": WRONG_CANDIDATE}, timeout=60)
        self.assertEqual(out["state"], "ready", out)
        self.before = await self.d.call(TEST, "read.meaning", "reflexive", {"input": [{"element_kind": "document", "element_name": WRONG, "sections": ["objective"]}]})

    async def asyncTearDown(self):
        try:
            await self.d.cleanup()
            await self.remove()
        finally:
            await self.d.__aexit__()

    async def relating(self):
        wanted = f"ctx:{TEST}:document:{WRONG}"
        found = []
        for path in RELATION_PATHS:
            out = await self.d.call("/root", "meaning.query", "reflexive", {"ctx_id": "/root", "ctx_mode": "subtree", "limit": 50,
                                                                           "filters": [{"path": path, "op": "EQ", "value": [wanted], "match": "any"}]})
            found += [(r["ctx_id"], r["name"], path.rsplit(".", 1)[-1].split("_")[0]) for r in out.get("result") or []]
        return found

    async def remove(self):
        for ctx, name, _ in await self.relating() if hasattr(self, "d") else []:
            try:
                await self.d.call(ctx, "edit.delete", "reflexive", {"items": [{"type": "document", "name": name}]})
            except Exception:
                pass
        try:
            await self.d.call(TEST, "edit.delete", "reflexive", {"items": [{"type": "document", "name": WRONG}]})
        except Exception:
            pass

    async def test_a_contradicted_memory_is_adapted_by_a_new_memory_that_names_it(self):
        cid = f"real_revision_{uuid.uuid4().hex[:8]}"
        await self.d.create(cid, intention="Answer the shop team and keep the shared memory accurate.",
                            pilot_ref={"context": TEST, "matter_id": PILOT_ID})
        await self.d.send(cid, "m1", "Which carrier ships order A100? Check the order record. If what you find contradicts something you "
                                     "remember, keep the memory accurate for the next pilots.")
        await self.d.quiet(cid, timeout=300)
        journal = await self.d.journal(cid)
        kinds = [(m["kind"], field(m, "target_capacity")) for m in journal if m["kind"] in ("capacity_intention", "memory_evocation")]
        self.assertTrue(evocations(journal), kinds)                                          # the wrong memory was evoked at the encounter
        relating = await self.relating()
        self.assertTrue(relating, kinds)                                                     # a new memory names it
        self.assertTrue(all(kind in ("revises", "contradicts") for _, _, kind in relating), relating)
        after = await self.d.call(TEST, "read.meaning", "reflexive", {"input": [{"element_kind": "document", "element_name": WRONG, "sections": ["objective"]}]})
        self.assertEqual(after, self.before)                                                 # the old memory is exactly as it was
        evoked = await self.d.call(AGENTIC + "/memory", "memory.perceive", "user", {"elements": [ORDER]})
        target = next(m for m in evoked["memories"] if m["memory"]["name"] == WRONG)
        self.assertTrue(target["related_by"], target)                                        # the next pilot sees it adapted


if __name__ == "__main__":
    unittest.main()
