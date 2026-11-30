"""Relations between memories (agentic_memory sections 91 to 96): a memory adapts another by naming it, never by rewriting it."""
import asyncio
import hashlib
import json
import os
import unittest

from .harness import covers                    # first: it puts the capacities on the import path
from .test_memory_read_memorize import ORDERS, PUBLISH, Base, candidate
import memory_perceive
import memory_prepare
import memory_read
from substrate import evocation, memory

BILLING = "/root/billing"
AGENTIC_DIR = os.path.normpath(os.path.join(os.path.dirname(__file__), "..", "..", "..", ".."))


def ref(ctx, name):
    return {"ctx_id": ctx, "element_kind": "document", "name": name}


def relation(ctx, name, kind):
    return {"memory": ref(ctx, name), "kind": kind}


class RelationsBase(Base):

    def setUp(self):
        super().setUp()
        self.w.local[memory.READ] = memory_read.run                                   # perception reads evocations through memory.read
        self.w.local[memory.PERCEIVE] = memory_perceive.run                           # preparation perceives through memory.perceive
        for name in ("memory_candidate", "element_ref", "memory_relation"):
            with open(os.path.join(AGENTIC_DIR, "memory", "schema", f"{name}.json"), encoding="utf-8") as h:
                self.w.schemas[("/root/agentic/memory", name)] = json.load(h)
        with open(os.path.join(AGENTIC_DIR, "prompt", "matter", "memory_memorize.txt"), encoding="utf-8") as h:
            self.w.matter_texts[("/root/agentic/prompt", "memory_memorize")] = h.read()
        self.memorize(candidate())                                                    # the experience that will be adapted

    def perceive(self, **params):
        return asyncio.run(memory_perceive.run(self.w.port(), params))

    def read_with(self, refs, depth="evocation", **extra):
        return asyncio.run(memory_read.run(self.w.port(), dict({"memories": refs, "depth": depth}, **extra)))

    def revise(self, name="timeout_unit_revised", kind="revises", ctx=ORDERS, target=("/root/shop/orders", "timeout_unit"), **over):
        return self.memorize(candidate(id=name, context=ctx, evocation=f"{kind}: the unit is milliseconds since version 2.",
                                       relations=[relation(*target, kind)], **over))


class MemoryMemorizeRelations(RelationsBase):
    @covers("Relations (agentic_memory section 91)", "A related memory is never modified")
    def test_a_revision_names_the_memory_it_adapts_which_stays_as_it_was(self):
        before = (json.dumps(self.w.documents[(ORDERS, "timeout_unit")], sort_keys=True), self.w.substance(ORDERS, "timeout_unit"))
        self.revise()
        self.revise(name="timeout_note", kind="complements", ctx=BILLING)                    # across Contexts
        branch = self.w.documents[(ORDERS, "timeout_unit_revised")]["objective"]["memory"]
        self.assertEqual(branch["revises_memory_id"], ["ctx:/root/shop/orders:document:timeout_unit"])
        self.assertNotIn("complements_memory_id", branch)                                    # only the kinds used
        self.assertEqual(self.w.documents[(BILLING, "timeout_note")]["objective"]["memory"]["complements_memory_id"],
                         ["ctx:/root/shop/orders:document:timeout_unit"])
        after = (json.dumps(self.w.documents[(ORDERS, "timeout_unit")], sort_keys=True), self.w.substance(ORDERS, "timeout_unit"))
        self.assertEqual(after, before)                                                      # never written, byte for byte

    def test_a_memory_without_relations_keeps_its_fingerprint_and_descriptor(self):
        checked = memory.check_candidate(candidate())
        self.assertNotIn("relations", checked)
        canonical = dict(checked, associations=memory.associated_ids(checked["associations"]))
        legacy = hashlib.sha256(json.dumps(canonical, sort_keys=True, ensure_ascii=False, separators=(",", ":")).encode()).hexdigest()
        self.assertEqual(memory.candidate_hash(checked), legacy)                              # the formula before relations existed
        self.assertFalse({k for k in self.w.documents[(ORDERS, "timeout_unit")]["objective"]["memory"] if k.endswith("_memory_id")})
        self.assertEqual(self.memorize(candidate())["created"], False)                       # the same candidate is still confirmed

    @covers("invalid: a relation that is not a memory_relation")
    def test_a_malformed_relation_is_invalid_before_any_write(self):
        before = sorted(self.w.documents)
        for bad in ([relation(ORDERS, "timeout_unit", "replaces")],                          # unknown kind
                    [{"memory": {"ctx_id": ORDERS, "element_kind": "capacity", "name": "x"}, "kind": "revises"}],
                    [relation(ORDERS, "new_one", "revises")],                                 # itself
                    [relation(ORDERS, "timeout_unit", "revises"), relation(ORDERS, "timeout_unit", "complements")],
                    [relation(ORDERS, f"m{i}", "revises") for i in range(17)],
                    "timeout_unit"):
            with self.subTest(bad=str(bad)[:60]):
                self.fails(lambda: self.memorize(candidate(id="new_one", relations=bad)), "invalid")
        self.assertEqual(sorted(self.w.documents), before)

    @covers("not_found: a related memory does not exist")
    def test_a_relation_to_what_is_not_a_ready_memory_is_not_found_and_correctable(self):
        self.w.put(ORDERS, "plain_doc", {"brique": {"kind": "document", "file": "document/plain_doc.md"}, "objective": {"name": "plain_doc"}}, "x")
        pending = memory.descriptor(memory.check_candidate(candidate(id="half_done")), "h")
        self.w.put(ORDERS, "half_done", pending)
        for name in ("absent_memory", "plain_doc", "half_done"):
            with self.subTest(name=name):
                error = self.fails(lambda: self.revise(name="adaptation", target=(ORDERS, name)), "not_found")
                self.assertEqual(error.details["problem"], "relation_not_found")
                self.assertEqual(error.details["relation"]["memory"]["name"], name)
        self.assertNotIn((ORDERS, "adaptation"), self.w.documents)                             # nothing created: the pilot corrects and retries

    @covers("The relations belong to the candidate")
    def test_the_relations_enter_the_fingerprint(self):
        self.revise(name="adaptation")
        self.fails(lambda: self.revise(name="adaptation", kind="contradicts"), "conflict")  # same id, other relation: another memorisation
        self.assertEqual(self.revise(name="adaptation")["created"], False)                    # the same one is confirmed


class MemoryPerceiveRelations(RelationsBase):
    @covers("Every evocation carries related_by", "A memory related to by others is still returned")
    def test_a_revised_memory_is_still_evoked_with_what_adapted_it(self):
        self.revise()
        self.revise(name="timeout_doubt", kind="contradicts")
        self.revise(name="timeout_note", kind="complements", ctx=BILLING)
        out = self.perceive(elements=[PUBLISH], limit=10)
        names = [m["memory"]["name"] for m in out["memories"]]
        self.assertIn("timeout_unit", names)                                                  # the revised memory is still evoked
        target = next(m for m in out["memories"] if m["memory"]["name"] == "timeout_unit")
        self.assertEqual([(r["kind"], r["memory"]["name"]) for r in target["related_by"]],
                         [("revises", "timeout_unit_revised"), ("contradicts", "timeout_doubt"), ("complements", "timeout_note")])
        self.assertTrue(target["related_by"][0]["evocation"].startswith("revises:"))
        self.assertFalse(target["related_truncated"])
        only = self.perceive(contexts=[BILLING])
        self.assertEqual([m["memory"]["name"] for m in only["memories"]], ["timeout_note"])    # the relating memory is not added where it was not found
        said = evocation.said({"memories": [target]})
        self.assertIn("  revised by /root/shop/orders / timeout_unit_revised: revises:", said)
        self.assertIn("  contradicted by /root/shop/orders / timeout_doubt", said)

    def test_more_relating_memories_than_related_by_holds_is_said(self):
        for i in range(memory.MAX_RELATED + 2):
            self.revise(name=f"revision_{i:02d}")
        target = next(m for m in self.perceive(contexts=[ORDERS], limit=20)["memories"] if m["memory"]["name"] == "timeout_unit")
        self.assertEqual(len(target["related_by"]), memory.MAX_RELATED)
        self.assertTrue(target["related_truncated"])
        self.assertIn("more memories relate to it", evocation.said({"memories": [target]}))


class MemoryReadRelations(RelationsBase):
    @covers("relations false (the default)", "relations true:")
    def test_reading_with_relations_gives_both_directions_and_reading_without_is_unchanged(self):
        self.revise()
        plain = self.read_with([ref(ORDERS, "timeout_unit"), ref(ORDERS, "timeout_unit_revised")])
        self.assertTrue(all(set(r) == {"memory", "depth", "content", "ok"} for r in plain["results"]))
        out = self.read_with([ref(ORDERS, "timeout_unit"), ref(ORDERS, "timeout_unit_revised")], relations=True)
        old, new = out["results"]
        self.assertEqual(old["relations"], [])
        self.assertEqual([(r["kind"], r["memory"]["name"]) for r in old["related_by"]], [("revises", "timeout_unit_revised")])
        self.assertEqual(new["relations"], [relation(ORDERS, "timeout_unit", "revises")])
        self.assertEqual(new["related_by"], [])
        self.fails(lambda: self.read_with([ref(ORDERS, "timeout_unit")], relations="yes"), "invalid")

    def test_a_related_memory_deleted_later_leaves_the_relation_and_is_simply_not_found(self):
        self.revise()
        del self.w.documents[(ORDERS, "timeout_unit")]
        out = self.read_with([ref(ORDERS, "timeout_unit_revised")], relations=True)
        self.assertEqual(out["results"][0]["relations"], [relation(ORDERS, "timeout_unit", "revises")])   # declared, kept
        self.assertTrue(out["results"][0]["ok"])


class MemoryPrepareRelations(RelationsBase):
    @covers("The existing memories come from memory.perceive and carry its related_by")
    def test_preparation_shows_what_was_already_adapted(self):
        self.revise()
        out = asyncio.run(memory_prepare.run(self.w.port(), {"context": ORDERS, "elements": [PUBLISH]}))
        target = next(m for m in out["memories"] if m["memory"]["name"] == "timeout_unit")
        self.assertEqual(target["related_by"][0]["memory"]["name"], "timeout_unit_revised")


if __name__ == "__main__":
    unittest.main()
