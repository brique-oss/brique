"""memory.perceive and memory.prepare against a world of Documents, line by line of their contracts."""
import asyncio
import json
import os
import unittest

from .harness import covers                    # first: it puts the capacities on the import path
from ..memory_world import MemoryWorld
import memory_memorize
import memory_perceive
import memory_prepare
import memory_read
from substrate import memory
from substrate.errors import AgenticError, EngineError

AGENTIC_DIR = os.path.normpath(os.path.join(os.path.dirname(__file__), "..", "..", "..", ".."))
PUBLISH = {"ctx_id": "/root/shop", "element_kind": "capacity", "name": "order.publish"}
SETTINGS = {"ctx_id": "/root/billing", "element_kind": "matter", "name": "billing_settings"}


def candidate(name, context, associations=(), semantic=None, evocation=None):
    return {"id": name, "context": context, "evocation": evocation or f"Evocation of {name}.", "description": f"Description of {name}.",
            "experience": f"Experience of {name}.", "associations": list(associations), "semantic": semantic or {}}


class Base(unittest.TestCase):
    def setUp(self):
        self.w = MemoryWorld()
        self.addCleanup(self.w.close)
        self.w.local[memory.READ] = memory_read.run
        self.w.local[memory.PERCEIVE] = memory_perceive.run
        for name in ("memory_candidate", "element_ref", "memory_relation"):
            with open(os.path.join(AGENTIC_DIR, "memory", "schema", f"{name}.json"), encoding="utf-8") as h:
                self.w.schemas[("/root/agentic/memory", name)] = json.load(h)
        with open(os.path.join(AGENTIC_DIR, "prompt", "matter", "memory_memorize.txt"), encoding="utf-8") as h:
            self.w.matter_texts[("/root/agentic/prompt", "memory_memorize")] = h.read()
        # in the orders Context: one associated with order.publish, one only located there; in billing: one associated across Contexts
        self.memorize(candidate("unit_mismatch", "/root/shop/orders", [PUBLISH], {"execution": {"failure": "unit_mismatch"}}))
        self.memorize(candidate("local_only", "/root/shop/orders", [], {"execution": {"failure": "timeout"}}))
        self.memorize(candidate("billing_side", "/root/billing", [PUBLISH, SETTINGS], {"execution": {"failure": "timeout"}}))
        self.w.calls.clear()

    def memorize(self, c):
        return asyncio.run(memory_memorize.run(self.w.port(), {"candidate": c}))

    def perceive(self, **params):
        return asyncio.run(memory_perceive.run(self.w.port(), params))

    def names(self, out):
        return [(m["memory"]["ctx_id"], m["memory"]["name"]) for m in out["memories"]]

    def fails(self, fn, code):
        with self.assertRaises(AgenticError) as ctx:
            fn()
        self.assertEqual(ctx.exception.code, code, str(ctx.exception))


class MemoryPerceiveContract(Base):

    @covers("Situated and associative matches are united", "Associations cross Context boundaries", "Order is deterministic",
            "Memories are deduplicated by architectural identity")
    def test_a_situation_unites_its_contexts_and_its_elements_in_a_stable_order(self):
        out = self.perceive(contexts=["/root/shop/orders"], elements=[PUBLISH])
        self.assertEqual(self.names(out), [("/root/billing", "billing_side"), ("/root/shop/orders", "unit_mismatch"), ("/root/shop/orders", "local_only")])
        by = {m["memory"]["name"]: m["matched_by"] for m in out["memories"]}
        self.assertEqual(by["unit_mismatch"], {"context": True, "elements": [PUBLISH], "semantic": False})      # one entry, both reasons
        self.assertEqual(by["billing_side"], {"context": False, "elements": [PUBLISH], "semantic": False})       # found across Contexts
        self.assertEqual(by["local_only"], {"context": True, "elements": [], "semantic": False})
        self.assertEqual(out["memories"][1]["evocation"], "Evocation of unit_mismatch.")

    @covers("Situated and associative matches are united; semantic filters then restrict the union")
    def test_semantic_filters_restrict_the_union_or_search_alone(self):
        timeout = [{"path": "objective.memory.meaning.execution.failure", "op": "EQ", "value": "timeout"}]
        restricted = self.perceive(contexts=["/root/shop/orders"], elements=[PUBLISH], semantic_filters=timeout)
        self.assertEqual(self.names(restricted), [("/root/billing", "billing_side"), ("/root/shop/orders", "local_only")])
        alone = self.perceive(semantic_filters=timeout)
        self.assertEqual(self.names(alone), [("/root/billing", "billing_side"), ("/root/shop/orders", "local_only")])
        self.assertTrue(all(m["matched_by"]["semantic"] for m in alone["memories"]))

    @covers("A situation with no Context, no element and no semantic filter is invalid", "invalid: empty situation")
    def test_an_empty_or_malformed_situation_is_invalid(self):
        for params in ({}, {"contexts": ["root/x"]}, {"elements": [{"ctx_id": "/root", "element_kind": "document", "name": "x"}]},
                       {"semantic_filters": [{"path": "objective.name", "op": "EQ", "value": "x"}]}, {"contexts": ["/root"], "limit": 0},
                       {"contexts": ["/root"], "limit": 101}):
            with self.subTest(params=params):
                self.fails(lambda: self.perceive(**params), "invalid")

    @covers("Only ready memories are returned")
    def test_a_pending_memory_is_never_perceived(self):
        self.w.documents[("/root/shop/orders", "local_only")]["objective"]["memory"]["state"] = "pending"
        self.assertNotIn(("/root/shop/orders", "local_only"), self.names(self.perceive(contexts=["/root/shop/orders"])))

    @covers("Exclusions are applied before the limit and the size bound", "Truncation is reported, never presented as exhaustive")
    def test_exclusions_come_before_the_limit_and_a_cut_is_said(self):
        excluded = [memory.ref_of("/root/billing", "billing_side")]
        out = self.perceive(contexts=["/root/shop/orders"], elements=[PUBLISH], exclude_memories=excluded, limit=2)
        self.assertEqual(self.names(out), [("/root/shop/orders", "unit_mismatch"), ("/root/shop/orders", "local_only")])
        self.assertFalse(out["truncated"])                                       # the exclusion freed a place: nothing was cut
        cut = self.perceive(contexts=["/root/shop/orders"], elements=[PUBLISH], limit=2)
        self.assertEqual((len(cut["memories"]), cut["truncated"]), (2, True))
        small = self.perceive(contexts=["/root/shop/orders"], elements=[PUBLISH], max_report_bytes=10)
        self.assertEqual((len(small["memories"]), small["truncated"]), (1, True))   # at least one, then the bound

    @covers("The internal search examines at most a bounded number of candidates")
    def test_every_search_is_bounded(self):
        self.perceive(contexts=["/root/shop/orders"], elements=[PUBLISH])
        self.assertTrue(memory_perceive.SCAN <= 1000)
        queries = [c for c in self.w.calls if c[1] == "meaning.query"]
        self.assertEqual(len(queries), 2 + 3)                                    # one per Context, one for all the elements together, one per kind of relation

    @covers("Only evocations are returned; no persistent write, no LLM inference")
    def test_perception_writes_nothing_and_returns_only_evocations(self):
        before = json.dumps(sorted((k, v) for k, v in self.w.documents.items()), sort_keys=True)
        out = self.perceive(contexts=["/root/shop/orders", "/root/billing"])
        self.assertEqual(json.dumps(sorted((k, v) for k, v in self.w.documents.items()), sort_keys=True), before)
        self.assertTrue(all(set(m) == {"memory", "evocation", "matched_by", "related_by", "related_truncated"} for m in out["memories"]))
        self.assertFalse({"edit.create", "edit.patch_meaning", "meaning.update"} & {c for _, c in self.w.calls})

    @covers("The canonical identities of the elements are built by the same function as in memory.memorize")
    def test_perception_and_memorisation_agree_on_identities(self):
        stored = self.w.documents[("/root/billing", "billing_side")]["objective"]["memory"]["associated_element_id"]
        self.assertIn(memory.element_id(SETTINGS), stored)
        self.assertEqual(self.names(self.perceive(elements=[SETTINGS])), [("/root/billing", "billing_side")])

    def test_a_search_that_fails_is_reported_unavailable_and_the_others_are_kept(self):
        out = self.perceive(contexts=["/root/nowhere", "/root/shop/orders"])
        self.assertEqual(out["unavailable"][0]["kind"], "context")
        self.assertEqual(len(out["memories"]), 2)


class MemoryPrepareContract(Base):
    def prepare(self, **params):
        return asyncio.run(memory_prepare.run(self.w.port(), params))

    @covers("No LLM inference is performed.", "No persistent memory is created.", "The intended Context and the proposed association elements are explicit.",
            "Existing memories are returned as evocations, through memory.perceive", "The existing memory vocabulary is advisory and extensible.",
            "The returned information respects applicable access policies.")
    def test_a_preparation_gives_the_disposition_the_schemas_the_vocabulary_and_the_existing_memories(self):
        out = self.prepare(context="/root/shop/orders", elements=[PUBLISH])
        self.assertEqual((out["context"], out["elements"]), ("/root/shop/orders", [PUBLISH]))
        self.assertTrue(out["prompt"].startswith("You are preparing to memorize an experience."))
        self.assertIn("evocation", out["schema"])
        self.assertFalse(any(k.startswith("_") for k in out["schema"]))
        self.assertEqual(out["schema"]["associations"], {"schema_ref": "element_ref", "cardinality": "many"})
        self.assertIn("ctx_id", out["referenced_schemas"]["element_ref"])
        self.assertEqual(sorted(out["referenced_schemas"]), ["element_ref", "memory_relation"])          # every gabarit the candidate refers to
        self.assertIn("kind", out["referenced_schemas"]["memory_relation"])
        self.assertEqual(out["vocabulary"], {"execution": {"failure": ["unit_mismatch", "timeout"]}})
        self.assertEqual([m["memory"]["name"] for m in out["memories"]], ["billing_side", "unit_mismatch", "local_only"])
        self.assertEqual(out["memorize"], {"ref": "/root/agentic/memory/memory.memorize", "target_type": "user"})
        self.assertFalse({"edit.create", "edit.patch_meaning", "meaning.update"} & {c for _, c in self.w.calls})

    @covers("An empty memory is a normal situation")
    def test_before_the_first_memory_the_vocabulary_is_empty_not_an_error(self):
        self.w.documents.clear()
        out = self.prepare(context="/root/shop/orders")
        self.assertEqual((out["vocabulary"], out["memories"], out["unavailable"]), ({}, [], []))
        self.w.vocabulary_error = EngineError("unavailable", "busy", "engine busy")
        self.assertEqual(self.prepare(context="/root/shop/orders")["unavailable"], [{"kind": "vocabulary", "reason": "busy"}])

    @covers("A bounded vocabulary or list of memories is reported as truncated")
    def test_a_large_vocabulary_or_memory_is_cut_and_said_so(self):
        out = self.prepare(context="/root/shop/orders", elements=[PUBLISH], limit=1, vocabulary_bytes=5)
        self.assertEqual((out["vocabulary_truncated"], out["truncated"], len(out["memories"])), (True, True, 1))

    @covers("invalid: context missing or not an absolute canonical path")
    def test_a_malformed_preparation_is_invalid(self):
        for params in ({}, {"context": "shop"}, {"context": "/root/shop", "elements": [{"ctx_id": "/root", "element_kind": "schema", "name": "x"}]}):
            with self.subTest(params=params):
                self.fails(lambda: self.prepare(**params), "invalid")

    @covers("not_found: the disposition Matter or the memory_candidate Schema is missing",
            "The perception, the disposition, the schemas and the vocabulary are all asked and awaited")
    def test_a_missing_disposition_or_schema_is_not_found(self):
        del self.w.matter_texts[("/root/agentic/prompt", "memory_memorize")]
        self.w.calls.clear()
        self.fails(lambda: self.prepare(context="/root/shop/orders"), "not_found")
        self.assertEqual(sum(1 for _, c in self.w.calls if c == "meaning.query"), 1 + 3)     # the perception went to its end: none left running
        self.setUp()
        del self.w.schemas[("/root/agentic/memory", "memory_candidate")]
        self.fails(lambda: self.prepare(context="/root/shop/orders"), "not_found")
        self.setUp()                                                                          # both missing: the disposition, first in the order
        del self.w.matter_texts[("/root/agentic/prompt", "memory_memorize")]
        del self.w.schemas[("/root/agentic/memory", "memory_candidate")]
        with self.assertRaises(AgenticError) as both:
            self.prepare(context="/root/shop/orders")
        self.assertIn("disposition", str(both.exception))


if __name__ == "__main__":
    unittest.main()
