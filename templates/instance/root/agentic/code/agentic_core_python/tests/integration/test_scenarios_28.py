"""Robustness of agentic memory through the real engine (agentic_memory.md sections 34, 44 to 47): concurrent memorisations, an interrupted
crystallisation, a corrupted substance, a memory deleted between perception and reading, and an evocation that is not repeated while the memory
is in the view. Every memory Document is deleted at the end."""
import asyncio
import json
import unittest

from .driver import AGENTIC, TEST, DriverError
from .scenarios_base import SKIP, SKIP_REASON, Scenario, awaited, intention, say

ECHO = {"ctx_id": TEST, "element_kind": "capacity", "name": "test.echo"}
PILOT_ID = "it_memory_pilot"
PILOT_DESCRIPTOR = {"brique": {"kind": "matter", "substance_mode": "brique", "substance_type": "text"},
                    "functional": {"format": "json", "schema_ref": "/root/agentic/pilot/schema/pilot_definition_data"},
                    "objective": {"name": PILOT_ID, "type": "pilot_definition",
                                  "description": "Scenario-driven pilot of the integration test, with agentic memory: the fake LLM decides."},
                    "subjective": {}}


def candidate(name, experience="x", associations=()):
    return {"id": name, "context": TEST, "evocation": f"Evocation of {name}.", "description": "d", "experience": experience,
            "associations": list(associations), "semantic": {"it_robust": {"name": name}}}


def ref(name):
    return {"ctx_id": TEST, "element_kind": "document", "name": name}


class MemoryScenario(Scenario):
    NAMES = ()

    async def asyncSetUp(self):
        await super().asyncSetUp()
        await self.remove()

    async def asyncTearDown(self):
        await self.remove()
        await super().asyncTearDown()

    async def remove(self):
        for name in self.NAMES:
            try:
                await self.d.call(TEST, "edit.delete", "reflexive", {"items": [{"type": "document", "name": name}]})
            except DriverError:
                pass

    async def memorize(self, c):
        return await self.d.call(AGENTIC + "/memory", "memory.memorize", "user", {"candidate": c}, timeout=60)

    async def substance_path(self, name):
        out = await self.d.call(TEST, "read.document", "reflexive", {"items": [{"name": name}]})
        return out["result"][0]["target"]["abs"]

    async def read(self, names, depth="full"):
        out = await self.d.call(AGENTIC + "/memory", "memory.read", "user", {"memories": [ref(n) for n in names], "depth": depth})
        return out["results"]

    async def perceived(self):
        out = await self.d.call(AGENTIC + "/memory", "memory.perceive", "user", {"contexts": [TEST]})
        return out, [m["memory"]["name"] for m in out["memories"]]


@unittest.skipIf(SKIP, SKIP_REASON)
class S101ConcurrentMemorisations(MemoryScenario):
    """Section 46: concurrent creations of one identity never overwrite silently and never publish a partial content."""
    PREFIX = "it_s101"
    NAMES = ("it_s101_same", "it_s101_contended")

    async def test_the_same_candidate_at_once_is_one_memory(self):
        outs = await asyncio.gather(*[self.memorize(candidate("it_s101_same")) for _ in range(6)])
        self.assertEqual([o["state"] for o in outs], ["ready"] * 6)
        self.assertEqual(sum(o["created"] for o in outs), 1, outs)
        self.assertEqual((await self.read(["it_s101_same"]))[0]["content"]["experience"], "x")

    async def test_different_candidates_of_one_identity_leave_one_winner_intact(self):
        results = await asyncio.gather(*[self.memorize(candidate("it_s101_contended", experience=f"version {i}")) for i in range(6)],
                                       return_exceptions=True)
        won = [i for i, r in enumerate(results) if isinstance(r, dict)]
        lost = [r for r in results if isinstance(r, Exception)]
        self.assertEqual(len(won), 1, results)
        self.assertTrue(all("conflict" in str(r) for r in lost), lost)
        stored = (await self.read(["it_s101_contended"]))[0]
        self.assertTrue(stored["ok"], stored)
        self.assertEqual(stored["content"]["experience"], f"version {won[0]}")     # the winner's content, whole


@unittest.skipIf(SKIP, SKIP_REASON)
class S102InterruptedCrystallisation(MemoryScenario):
    """Sections 44 and 45: a memory left pending (its substance not written) is never perceived nor read; the same candidate resumes it."""
    PREFIX = "it_s102"
    NAMES = ("it_s102_pending",)

    async def test_a_pending_memory_is_invisible_until_the_same_candidate_resumes_it(self):
        c = candidate("it_s102_pending")
        await self.memorize(c)
        # the state of an interruption after edit.create: pending, the substance empty
        await self.d.call(TEST, "edit.patch_meaning", "reflexive", {"items": [{"type": "document", "name": c["id"], "semantic_patch": {
            "operations": [{"op": "set", "path": ["objective", "memory", "state"], "value": "pending"}]}}]})
        with open(await self.substance_path(c["id"]), "w") as handle:
            handle.write("")
        await self.d.until(lambda: self._absent(c["id"]), "the pending memory leaves the perception", timeout=15)
        self.assertEqual((await self.read([c["id"]]))[0]["error"]["reason"], "not_ready")
        out = await self.memorize(c)
        self.assertEqual((out["state"], out["created"]), ("ready", False))
        self.assertIn(c["id"], (await self.perceived())[1])
        self.assertEqual((await self.read([c["id"]]))[0]["content"]["evocation"], c["evocation"])

    async def _absent(self, name):
        return name not in (await self.perceived())[1]


@unittest.skipIf(SKIP, SKIP_REASON)
class S103CorruptedSubstance(MemoryScenario):
    """Section 47: a substance that is not a memory is never returned as content, is reported unavailable by a perception, and the same
    candidate restores it."""
    PREFIX = "it_s103"
    NAMES = ("it_s103_broken", "it_s103_sound")

    async def test_a_broken_substance_is_reported_and_the_same_candidate_restores_it(self):
        broken, sound = candidate("it_s103_broken"), candidate("it_s103_sound")
        await self.memorize(broken)
        await self.memorize(sound)
        with open(await self.substance_path(broken["id"]), "w") as handle:
            handle.write('{"evocation": "half')
        results = await self.read([broken["id"], sound["id"]], "evocation")
        self.assertEqual([r["ok"] for r in results], [False, True])
        self.assertEqual(results[0]["error"]["reason"], "invalid_substance")
        out, names = await self.perceived()
        self.assertNotIn(broken["id"], names)
        self.assertIn(sound["id"], names)
        self.assertIn({"kind": "memory", "ref": ref(broken["id"]), "reason": "invalid_substance"}, out["unavailable"])
        restored = await self.memorize(broken)
        self.assertEqual((restored["state"], restored["created"]), ("ready", False))
        self.assertEqual((await self.read([broken["id"]]))[0]["content"]["evocation"], broken["evocation"])


@unittest.skipIf(SKIP, SKIP_REASON)
class S104DeletedBetweenPerceptionAndReading(MemoryScenario):
    """A memory deleted after it was perceived is answered not_found when read; the others are still read."""
    PREFIX = "it_s104"
    NAMES = ("it_s104_gone", "it_s104_kept")

    async def test_a_memory_that_disappears_is_not_found_and_the_others_are_read(self):
        await self.memorize(candidate("it_s104_gone"))
        await self.memorize(candidate("it_s104_kept"))
        _, names = await self.perceived()
        self.assertTrue({"it_s104_gone", "it_s104_kept"} <= set(names))
        await self.d.call(TEST, "edit.delete", "reflexive", {"items": [{"type": "document", "name": "it_s104_gone"}]})
        results = await self.read(["it_s104_gone", "it_s104_kept"])
        self.assertEqual([r["ok"] for r in results], [False, True])
        self.assertEqual(results[0]["error"]["reason"], "not_found")


@unittest.skipIf(SKIP, SKIP_REASON)
class S105EvocationNotRepeated(MemoryScenario):
    """Section 34: a memory evoked once is not evoked again while it is in the view; the encounter of the next message records the point
    reached (memory_perceived) instead."""
    PREFIX = "it_s105"
    NAMES = ("it_s105_echo",)

    async def test_the_second_encounter_does_not_evoke_the_memory_again(self):
        d, cid = self.d, self.PREFIX
        pilot = dict(await d.content(TEST, "it_pilot"), id=PILOT_ID, memory={"automatic_evocation": True})
        if await d.exists(TEST, PILOT_ID):
            await d.write(TEST, PILOT_ID, pilot)
        else:
            await d.call(TEST, "matter.create", "matter", {"matter_id": PILOT_ID, "matter": PILOT_DESCRIPTOR, "payload": json.dumps(pilot)})
        await self.memorize(candidate("it_s105_echo", associations=[ECHO]))
        call = lambda iid: awaited(intention(iid, f"{TEST}/test.echo", {"payload": iid}, "user"))   # noqa: E731
        await d.reset_world([
            {"when": {"continuity": cid, "stimulus": "active_wait_result"}, "then": {"output": say("echoed")}},
            {"when": {"continuity": cid, "message_id": f"{cid}_m1"}, "then": {"output": call("e1")}},
            {"when": {"continuity": cid, "message_id": f"{cid}_m2"}, "then": {"output": call("e2")}},
        ])
        await d.create(cid, intention="Echo things.", pilot_ref={"context": TEST, "matter_id": PILOT_ID})
        await d.send(cid, f"{cid}_m1", "echo once")
        await d.quiet(cid, timeout=60)
        await d.send(cid, f"{cid}_m2", "echo again")
        await d.quiet(cid, timeout=60)
        journal = await d.journal(cid)
        self.assertEqual([m["kind"] for m in journal].count("memory_evocation"), 1)
        perceived = [m for m in journal if m["kind"] == "event" and isinstance(m["content"], dict) and m["content"].get("event") == "memory_perceived"]
        self.assertTrue(perceived, [m["kind"] for m in journal])


if __name__ == "__main__":
    unittest.main()
