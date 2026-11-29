"""memory.read and memory.memorize against a world of Documents (tests/memory_world.py), line by line of their contracts."""
import asyncio
import json
import os
import unittest

from .harness import covers                    # first: it puts the capacities on the import path
from ..memory_world import MemoryWorld
import memory_memorize
import memory_read
from substrate import memory
from substrate.errors import AgenticError

ORDERS = "/root/shop/orders"
PUBLISH = {"ctx_id": "/root/shop", "element_kind": "capacity", "name": "order.publish"}
SETTINGS = {"ctx_id": "/root/billing", "element_kind": "matter", "name": "billing_settings"}


def candidate(**over):
    c = {"id": "timeout_unit", "context": ORDERS, "evocation": "A timeout in seconds made the publication fail.",
         "description": "order.publish expects milliseconds; a timeout given in seconds failed; converting it worked.",
         "experience": "Full account: the timeout 30 was read as 30 ms; with 30000 the publication succeeded.",
         "associations": [PUBLISH, SETTINGS], "semantic": {"execution": {"failure": "unit_mismatch", "resolution": "parameter_conversion"}}}
    c.update(over)
    return c


class Base(unittest.TestCase):
    def setUp(self):
        self.w = MemoryWorld()
        self.addCleanup(self.w.close)

    def memorize(self, cand):
        return asyncio.run(memory_memorize.run(self.w.port(), {"candidate": cand}))

    def read(self, refs, depth):
        return asyncio.run(memory_read.run(self.w.port(), {"memories": refs, "depth": depth}))

    def fails(self, fn, code):
        with self.assertRaises(AgenticError) as ctx:
            fn()
        self.assertEqual(ctx.exception.code, code, str(ctx.exception))
        return ctx.exception


class MemoryMemorizeContract(Base):

    @covers("One memorisation corresponds to one Document", "The identity (id), the three depths, the associations and the meanings are supplied by the pilot",
            "The architectural fields", "No intermediate persistent Matter is created", "The associated elements are never modified")
    def test_a_candidate_becomes_one_ready_memory_document_in_its_context(self):
        out = self.memorize(candidate())
        self.assertEqual(out, {"memory": {"ctx_id": ORDERS, "element_kind": "document", "name": "timeout_unit"}, "state": "ready",
                               "created": True, "indexed": True})
        self.assertEqual(list(self.w.documents), [(ORDERS, "timeout_unit")])                      # one Document, in candidate.context only
        d = self.w.documents[(ORDERS, "timeout_unit")]
        self.assertEqual(d["brique"], {"kind": "document", "file": "document/timeout_unit.memory", "ref": ""})
        self.assertEqual(d["objective"]["description"], candidate()["evocation"])
        branch = d["objective"]["memory"]
        self.assertEqual(branch["state"], "ready")
        self.assertEqual(branch["associated_element_id"], ["ctx:/root/billing:matter:billing_settings", "ctx:/root/shop:capacity:order.publish"])
        self.assertEqual(branch["meaning"], candidate()["semantic"])
        self.assertEqual(branch["candidate_hash"], memory.candidate_hash(memory.check_candidate(candidate())))
        self.assertEqual(json.loads(self.w.substance(ORDERS, "timeout_unit")),
                         {k: candidate()[k] for k in ("evocation", "description", "experience")})
        caps = [c for _, c in self.w.calls]
        self.assertEqual(caps, ["edit.create", "read.document", "edit.patch_meaning", "meaning.query"])   # no Matter, no edit of an associated element, no control

    def test_a_candidate_cannot_set_the_architectural_fields(self):
        self.memorize(candidate(state="ready", associated_element_id=["ctx:/root:capacity:x"], brique={"kind": "matter"}))
        branch = self.w.documents[(ORDERS, "timeout_unit")]["objective"]["memory"]
        self.assertEqual(sorted(branch), ["associated_element_id", "candidate_hash", "meaning", "state"])
        self.assertNotIn("ctx:/root:capacity:x", branch["associated_element_id"])

    @covers("An existing different memory is never overwritten", "conflict: a memory of the same id exists")
    def test_the_same_id_with_another_experience_is_a_conflict_and_overwrites_nothing(self):
        self.memorize(candidate())
        before = self.w.substance(ORDERS, "timeout_unit")
        self.fails(lambda: self.memorize(candidate(experience="Something else happened.")), "conflict")
        self.assertEqual(self.w.substance(ORDERS, "timeout_unit"), before)
        self.w.put(ORDERS, "notes", {"brique": {"kind": "document", "file": "document/notes.md", "ref": ""}, "objective": {"name": "notes"}})
        self.fails(lambda: self.memorize(candidate(id="notes")), "conflict")                         # a Document of that name that is not a memory

    @covers("The same candidate again is idempotent", "A failure after the creation leaves a pending Document")
    def test_the_same_candidate_resumes_a_pending_memory_and_confirms_a_ready_one(self):
        c = memory.check_candidate(candidate())
        self.w.put(ORDERS, "timeout_unit", memory.descriptor(c, memory.candidate_hash(c)), "")       # interrupted after the creation
        self.assertEqual(self.read([memory.ref_of(ORDERS, "timeout_unit")], "evocation")["results"][0]["error"]["reason"], "not_ready")
        out = self.memorize(candidate())
        self.assertEqual((out["state"], out["created"]), ("ready", False))
        self.assertEqual(json.loads(self.w.substance(ORDERS, "timeout_unit"))["evocation"], c["evocation"])
        again = self.memorize(candidate())
        self.assertEqual((again["state"], again["created"], again["indexed"]), ("ready", False, True))
        self.assertEqual([c for _, c in self.w.calls].count("edit.patch_meaning"), 1)               # a ready memory is confirmed, not rewritten

    @covers("The same candidate again is idempotent")
    def test_the_same_candidate_restores_a_broken_substance_and_leaves_a_sound_one(self):
        self.memorize(candidate())
        path = self.w.path(ORDERS, "document/timeout_unit.memory")
        with open(path, "w") as h:
            h.write('{"evocation": "half')
        self.assertEqual((self.memorize(candidate())["created"]), False)
        self.assertEqual(json.loads(self.w.substance(ORDERS, "timeout_unit"))["evocation"], candidate()["evocation"])
        before = os.stat(path).st_mtime_ns
        self.memorize(candidate())
        self.assertEqual(os.stat(path).st_mtime_ns, before)                                       # a sound substance is not rewritten

    @covers("The memory is reported ready only when its substance is written and valid and meaning.query finds the Document ready")
    def test_a_memory_the_projection_does_not_show_is_reported_pending(self):
        memory_memorize.INDEX_WAIT_S = 0.3
        self.addCleanup(setattr, memory_memorize, "INDEX_WAIT_S", 5.0)
        self.w.index_lag.add((ORDERS, "timeout_unit"))
        out = self.memorize(candidate())
        self.assertEqual((out["state"], out["indexed"]), ("pending", False))
        self.w.index_lag.clear()                                                                  # the projection caught up
        again = self.memorize(candidate())
        self.assertEqual((again["state"], again["indexed"]), ("ready", True))

    @covers("invalid: the candidate does not conform to memory_candidate")
    def test_a_malformed_candidate_is_invalid_and_writes_nothing(self):
        for bad in (None, candidate(id="Bad/Name"), candidate(id="UPPER"), candidate(context="root/shop"), candidate(context="/root/../etc"),
                    candidate(evocation=""), candidate(evocation="two\nlines"), candidate(associations=[{"ctx_id": "/root", "element_kind": "context", "name": "x"}]),
                    candidate(associations="not a list"), candidate(semantic=["tag"]), candidate(semantic={"a": "x" * 121}),
                    candidate(semantic={"a": {"_b": "c"}}), {k: v for k, v in candidate().items() if k != "experience"}):
            with self.subTest(bad=bad):
                self.fails(lambda: self.memorize(bad), "invalid")
        self.assertEqual(self.w.documents, {})

    @covers("not_found: candidate.context is not a Context of the instance")
    def test_an_unknown_context_is_not_found(self):
        self.fails(lambda: self.memorize(candidate(context="/root/nowhere")), "not_found")

    @covers("refused: the policy of the pilot forbids writing in candidate.context, or the caller may not create a Document there",
            "The Context written must be allowed to the caller")
    def test_a_context_the_caller_may_not_write_is_refused_by_the_engine(self):
        self.w.refused_contexts.add(ORDERS)
        self.fails(lambda: self.memorize(candidate()), "refused")
        self.assertEqual(self.w.documents, {})


class MemoryReadContract(Base):
    def setUp(self):
        super().setUp()
        self.memorize(candidate())
        self.memorize(candidate(id="second", evocation="Another one.", associations=[]))
        self.w.calls.clear()
        self.one, self.two = memory.ref_of(ORDERS, "timeout_unit"), memory.ref_of(ORDERS, "second")

    @covers("The content returned is the stored value, unchanged", "Only the requested depth is returned")
    def test_each_depth_returns_the_stored_value(self):
        c = candidate()
        for depth, expected in (("evocation", c["evocation"]), ("description", c["description"]),
                                ("full", {k: c[k] for k in ("evocation", "description", "experience")})):
            with self.subTest(depth=depth):
                out = self.read([self.one], depth)
                self.assertEqual(out, {"results": [{"memory": self.one, "depth": depth, "content": expected, "ok": True}], "total": 1})

    @covers("Only memory Documents are read")
    def test_a_document_that_is_not_a_memory_is_answered_not_a_memory(self):
        self.w.put(ORDERS, "notes", {"brique": {"kind": "document", "file": "document/notes.md", "ref": ""}, "objective": {"name": "notes"}}, "text")
        self.assertEqual(self.read([memory.ref_of(ORDERS, "notes")], "full")["results"][0]["error"]["reason"], "not_a_memory")

    @covers("A memory whose objective.memory.state is not ready is never returned")
    def test_a_pending_memory_is_never_returned(self):
        self.w.documents[(ORDERS, "second")]["objective"]["memory"]["state"] = "pending"
        self.assertEqual(self.read([self.two], "evocation")["results"][0]["error"]["reason"], "not_ready")

    @covers("The substance is the file named by brique.file, resolved through read.document", "No persistent write, no LLM inference")
    def test_the_substance_comes_from_read_document_and_nothing_is_written(self):
        before = {k: json.dumps(v, sort_keys=True) for k, v in self.w.documents.items()}, self.w.substance(ORDERS, "timeout_unit")
        self.read([self.one, self.two, self.one], "description")
        self.assertEqual([c for _, c in self.w.calls], ["read.meaning", "read.document"])             # two calls for the Context, nothing else
        self.assertEqual(({k: json.dumps(v, sort_keys=True) for k, v in self.w.documents.items()}, self.w.substance(ORDERS, "timeout_unit")), before)

    @covers("A failure concerning one memory is reported in its own entry", "Only what the caller may read is returned")
    def test_one_bad_reference_does_not_hide_the_others(self):
        with open(self.w.path(ORDERS, "document/second.memory"), "w") as h:
            h.write("{not json")
        out = self.read([self.one, memory.ref_of(ORDERS, "absent"), self.two, memory.ref_of("/root/nowhere", "x")], "evocation")
        self.assertEqual([r["ok"] for r in out["results"]], [True, False, False, False])
        self.assertEqual([r.get("error", {}).get("reason") for r in out["results"][1:]], ["not_found", "invalid_substance", "context_unreachable"])

    @covers("Fails with invalid when memories is absent or empty")
    def test_a_malformed_request_is_invalid(self):
        for params in ({}, {"memories": [], "depth": "full"}, {"memories": [self.one], "depth": "summary"},
                       {"memories": [{"ctx_id": ORDERS, "element_kind": "matter", "name": "x"}], "depth": "full"}):
            with self.subTest(params=params):
                self.fails(lambda: asyncio.run(memory_read.run(self.w.port(), params)), "invalid")


if __name__ == "__main__":
    unittest.main()
