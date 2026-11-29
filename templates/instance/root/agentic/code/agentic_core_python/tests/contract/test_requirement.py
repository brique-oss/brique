"""The five requirement capacities against a world of Documents (tests/memory_world.py), line by line of their contracts."""
import asyncio
import json
import os
import unittest

from .harness import covers                    # first: it puts the capacities on the import path
from ..memory_world import MemoryWorld
import requirement_emit
import requirement_perceive
import requirement_prepare
import requirement_read
import requirement_resolve
from substrate import memory, requirement
from substrate.errors import AgenticError, EngineError

AGENTIC_DIR = os.path.normpath(os.path.join(os.path.dirname(__file__), "..", "..", "..", ".."))
AGENTIC = "/root/agentic"
ORDERS = "/root/shop/orders"
ACTIVATE = {"ctx_id": AGENTIC, "element_kind": "capacity", "name": "pilot.activate"}
SETTINGS = {"ctx_id": "/root/billing", "element_kind": "matter", "name": "billing_settings"}
SOLVER = {"ctx_id": "/root/shop", "element_kind": "capacity", "name": "constraint.solve"}
SEMANTIC = {"cognition": {"reasoning": {"method": "constraint_resolution"}}}


def candidate(name="constraint_resolution_missing", context=AGENTIC, associations=(ACTIVATE,), semantic=None, **over):
    c = {"id": name, "context": context, "evocation": f"No formal constraint solver available ({name}).",
         "description": "Pilots cannot delegate explicit constraint satisfaction.",
         "requirement": {"situation": "A planning activity must satisfy simultaneous constraints.",
                         "need": "A configurable transformation that resolves explicit constraints.",
                         "purpose": "Improve reliability of planning.", "constraints": ["Configurable at invocation"],
                         "expected_results": ["Distinguish satisfiable, unsatisfiable and unknown"]},
         "associations": list(associations), "semantic": SEMANTIC if semantic is None else semantic}
    c.update(over)
    return c


def need(**over):
    n = dict(candidate()["requirement"])
    n.update(over)
    return n


class Base(unittest.TestCase):
    def setUp(self):
        self.w = MemoryWorld()
        self.addCleanup(self.w.close)
        self.w.local[requirement.READ] = requirement_read.run
        self.w.local[requirement.PERCEIVE] = requirement_perceive.run
        for name in ("requirement_candidate", "element_ref"):
            with open(os.path.join(AGENTIC_DIR, "requirement", "schema", f"{name}.json"), encoding="utf-8") as h:
                self.w.schemas[(requirement.CONTEXT, name)] = json.load(h)
        with open(os.path.join(AGENTIC_DIR, "prompt", "matter", "requirement_emit.txt"), encoding="utf-8") as h:
            self.w.matter_texts[("/root/agentic/prompt", "requirement_emit")] = h.read()

    def emit(self, cand):
        return asyncio.run(requirement_emit.run(self.w.port(), {"candidate": cand}))

    def read(self, refs, depth):
        return asyncio.run(requirement_read.run(self.w.port(), {"requirements": refs, "depth": depth}))

    def perceive(self, **params):
        return asyncio.run(requirement_perceive.run(self.w.port(), params))

    def resolve(self, ref, status="satisfied", description="constraint.solve resolves explicit constraints.", elements=(SOLVER,)):
        return asyncio.run(requirement_resolve.run(self.w.port(), {"requirement": ref, "status": status,
                                                                    "resolution": {"description": description, "elements": list(elements)}}))

    def branch(self, ctx, name):
        return self.w.documents[(ctx, name)]["objective"]["requirement"]

    def fails(self, fn, code, reason=None):
        with self.assertRaises(AgenticError) as ctx:
            fn()
        self.assertEqual(ctx.exception.code, code, str(ctx.exception))
        if reason is not None:
            self.assertEqual(ctx.exception.reason, reason, str(ctx.exception))
        return ctx.exception

    def caps(self):
        return [c for _, c in self.w.calls]


# ====================================================================================================== requirement.emit
class RequirementEmitContract(Base):
    REF = memory.ref_of(AGENTIC, "constraint_resolution_missing")

    @covers("One emission corresponds to one Document", "The identity (id), the expressions, the need, the associations and the meanings are supplied",
            "The architectural fields", "No intermediate persistent Matter is created", "The associated elements are never modified",
            "Recording a need grants no authority to realise it.")
    def test_a_candidate_becomes_one_ready_open_requirement_document_in_its_context(self):
        out = self.emit(candidate())
        self.assertEqual(out, {"requirement": self.REF, "state": "ready", "status": "open", "created": True, "indexed": True})
        self.assertEqual(list(self.w.documents), [(AGENTIC, "constraint_resolution_missing")])
        d = self.w.documents[(AGENTIC, "constraint_resolution_missing")]
        self.assertEqual(d["brique"], {"kind": "document", "file": "document/constraint_resolution_missing.requirement", "ref": ""})
        self.assertEqual(d["functional"], {"content_kind": "json", "source_kind": "local", "mime_type": "application/json"})
        self.assertEqual(d["objective"]["description"], candidate()["evocation"])
        self.assertEqual(self.branch(AGENTIC, "constraint_resolution_missing"), {
            "state": "ready", "status": "open", "associated_element_id": ["ctx:/root/agentic:capacity:pilot.activate"],
            "candidate_hash": requirement.candidate_hash(requirement.check_candidate(candidate())), "meaning": SEMANTIC})
        self.assertEqual(json.loads(self.w.substance(AGENTIC, "constraint_resolution_missing")),
                         {k: candidate()[k] for k in ("evocation", "description", "requirement")})
        self.assertEqual(self.caps(), ["edit.create", "read.document", "edit.patch_meaning", "meaning.query"])   # no Matter, no architect, no control

    def test_a_candidate_cannot_set_the_architectural_fields(self):
        self.emit(candidate(state="ready", status="satisfied", associated_element_id=["ctx:/root:capacity:x"], brique={"kind": "matter"}))
        branch = self.branch(AGENTIC, "constraint_resolution_missing")
        self.assertEqual(sorted(branch), ["associated_element_id", "candidate_hash", "meaning", "state", "status"])
        self.assertEqual(branch["status"], "open")

    @covers("The meanings are written under objective.requirement.meaning, never under objective.cognition")
    def test_meanings_never_reach_objective_cognition(self):
        self.emit(candidate())
        objective = self.w.documents[(AGENTIC, "constraint_resolution_missing")]["objective"]
        self.assertNotIn("cognition", objective)
        self.assertEqual(objective["requirement"]["meaning"], SEMANTIC)
        with self.assertRaises(AgenticError):                       # the cognitive vocabulary of the resources is not touched
            asyncio.run(self.w.port().call_capacity("/root/vocabulary.query", {"axis": "objective", "path": "cognition"}, to_type="reflexive"))

    def test_every_admitted_kind_may_be_associated_and_associations_may_be_empty(self):
        refs = [{"ctx_id": "/root/shop", "element_kind": k, "name": f"x_{k}"} for k in requirement.ELEMENT_KINDS]
        self.emit(candidate(associations=refs))
        self.assertEqual(len(self.branch(AGENTIC, "constraint_resolution_missing")["associated_element_id"]), 5)
        self.emit(candidate(name="no_association", associations=[], semantic={}))
        self.assertEqual(self.branch(AGENTIC, "no_association")["associated_element_id"], [])

    @covers("An existing different Requirement is never overwritten", "conflict: a Requirement of the same id exists")
    def test_the_same_id_with_another_need_is_a_conflict_and_overwrites_nothing(self):
        self.emit(candidate())
        before = self.w.substance(AGENTIC, "constraint_resolution_missing")
        self.fails(lambda: self.emit(candidate(requirement=need(need="Something else."))), "conflict")
        self.assertEqual(self.w.substance(AGENTIC, "constraint_resolution_missing"), before)
        self.w.put(AGENTIC, "notes", {"brique": {"kind": "document", "file": "document/notes.md", "ref": ""}, "objective": {"name": "notes"}})
        self.fails(lambda: self.emit(candidate(name="notes")), "conflict")                  # a Document of that name that is not a Requirement
        m = memory.check_candidate({"id": "a_memory", "context": AGENTIC, "evocation": "e", "description": "d", "experience": "x", "semantic": {}})
        self.w.put(AGENTIC, "a_memory", memory.descriptor(m, memory.candidate_hash(m)), "{}")
        self.fails(lambda: self.emit(candidate(name="a_memory")), "conflict")               # a memory is not a Requirement

    @covers("The same candidate again is idempotent", "A failure after the creation leaves a pending Document")
    def test_the_same_candidate_resumes_a_pending_requirement_and_confirms_a_ready_one(self):
        c = requirement.check_candidate(candidate())
        self.w.put(AGENTIC, c["id"], requirement.descriptor(c, requirement.candidate_hash(c)), "")      # interrupted after the creation
        self.assertEqual(self.read([self.REF], "evocation")["results"][0]["error"]["reason"], "not_ready")
        self.assertEqual(self.perceive(contexts=[AGENTIC])["requirements"], [])
        out = self.emit(candidate())
        self.assertEqual((out["state"], out["status"], out["created"]), ("ready", "open", False))
        self.assertEqual(json.loads(self.w.substance(AGENTIC, c["id"]))["evocation"], c["evocation"])
        again = self.emit(candidate())
        self.assertEqual((again["state"], again["created"], again["indexed"]), ("ready", False, True))
        self.assertEqual(self.caps().count("edit.patch_meaning"), 1)                         # a ready Requirement is confirmed, not rewritten

    @covers("The same candidate again is idempotent")
    def test_the_same_candidate_restores_a_broken_substance_and_leaves_a_sound_one(self):
        self.emit(candidate())
        path = self.w.path(AGENTIC, "document/constraint_resolution_missing.requirement")
        with open(path, "w") as h:
            h.write('{"evocation": "half')
        self.assertFalse(self.emit(candidate())["created"])
        self.assertEqual(json.loads(self.w.substance(AGENTIC, "constraint_resolution_missing"))["requirement"], candidate()["requirement"])
        before = os.stat(path).st_mtime_ns
        self.emit(candidate())
        self.assertEqual(os.stat(path).st_mtime_ns, before)                                 # a sound substance is not rewritten

    @covers("A retry never reopens a Requirement")
    def test_a_retry_after_the_resolution_confirms_it_without_reopening(self):
        self.emit(candidate())
        self.resolve(self.REF)
        before = json.dumps(self.w.documents[(AGENTIC, "constraint_resolution_missing")], sort_keys=True)
        out = self.emit(candidate())
        self.assertEqual((out["status"], out["created"], out["state"]), ("satisfied", False, "ready"))
        self.assertEqual(json.dumps(self.w.documents[(AGENTIC, "constraint_resolution_missing")], sort_keys=True), before)

    @covers("The Requirement is reported ready only when its substance is written and valid and meaning.query finds the Document ready")
    def test_a_requirement_the_projection_does_not_show_is_reported_pending(self):
        requirement_emit.INDEX_WAIT_S = 0.3
        self.addCleanup(setattr, requirement_emit, "INDEX_WAIT_S", 5.0)
        self.w.index_lag.add((AGENTIC, "constraint_resolution_missing"))
        out = self.emit(candidate())
        self.assertEqual((out["state"], out["indexed"]), ("pending", False))
        self.assertNotIn("meaning.update", self.caps())                                       # the refresh is the instance's, never forced
        self.w.index_lag.clear()
        again = self.emit(candidate())
        self.assertEqual((again["state"], again["indexed"]), ("ready", True))

    @covers("invalid: the candidate does not conform to requirement_candidate")
    def test_a_malformed_candidate_is_invalid_and_writes_nothing(self):
        without = lambda key: {k: v for k, v in candidate().items() if k != key}        # noqa: E731
        for bad in (None, candidate(name="Bad/Name"), candidate(context="root/agentic"), candidate(context="/root/../etc"),
                    candidate(evocation=""), candidate(evocation="two\nlines"), candidate(description="  "),
                    candidate(requirement="a need"), candidate(requirement=need(situation="")), candidate(requirement=need(purpose=3)),
                    candidate(requirement=need(expected_results=[])), candidate(requirement=need(expected_results="one")),
                    candidate(requirement=need(constraints=[""])), candidate(requirement={k: v for k, v in need().items() if k != "constraints"}),
                    candidate(associations=[{"ctx_id": AGENTIC, "element_kind": "context", "name": "x"}]), candidate(associations="none"),
                    candidate(semantic=["tag"]), candidate(semantic={"a": "x" * 121}), candidate(semantic={"a": {"_b": "c"}}),
                    without("requirement"), without("semantic"), without("evocation")):
            with self.subTest(bad=bad):
                self.fails(lambda: self.emit(bad), "invalid")
        self.assertEqual(self.w.documents, {})

    @covers("not_found: candidate.context is not a Context of the instance")
    def test_an_unknown_context_is_not_found(self):
        self.fails(lambda: self.emit(candidate(context="/root/nowhere")), "not_found")

    @covers("refused: the policy of the pilot forbids writing in candidate.context, or the caller may not create a Document there",
            "The Context written must be allowed to the caller")
    def test_a_context_the_caller_may_not_write_is_refused_by_the_engine(self):
        self.w.refused_contexts.add(AGENTIC)
        self.fails(lambda: self.emit(candidate()), "refused")
        self.assertEqual(self.w.documents, {})

    def test_the_hash_ignores_the_order_of_associations(self):
        a = requirement.check_candidate(candidate(associations=[ACTIVATE, SETTINGS]))
        b = requirement.check_candidate(candidate(associations=[SETTINGS, ACTIVATE, SETTINGS]))
        self.assertEqual(requirement.candidate_hash(a), requirement.candidate_hash(b))


# ====================================================================================================== requirement.read
class RequirementReadContract(Base):
    def setUp(self):
        super().setUp()
        self.emit(candidate())
        self.emit(candidate(name="second", associations=[]))
        self.w.calls.clear()
        self.one, self.two = memory.ref_of(AGENTIC, "constraint_resolution_missing"), memory.ref_of(AGENTIC, "second")

    @covers("The content returned is the stored value, unchanged", "Only the requested depth is returned")
    def test_each_depth_returns_the_stored_value_and_the_status(self):
        c = candidate()
        full = {"evocation": c["evocation"], "description": c["description"], "requirement": c["requirement"], "semantic": SEMANTIC,
                "associated_element_id": ["ctx:/root/agentic:capacity:pilot.activate"]}
        for depth, expected in (("evocation", c["evocation"]), ("description", c["description"]), ("full", full)):
            with self.subTest(depth=depth):
                out = self.read([self.one], depth)
                self.assertEqual(out, {"results": [{"requirement": self.one, "depth": depth, "content": expected, "status": "open", "ok": True}], "total": 1})
        self.resolve(self.one)
        out = self.read([self.one], "full")["results"][0]
        self.assertEqual((out["status"], out["content"]["resolution"]),
                         ("satisfied", {"description": "constraint.solve resolves explicit constraints.",
                                        "resolved_element_id": ["ctx:/root/shop:capacity:constraint.solve"]}))
        self.assertEqual(list(out["content"]), ["evocation", "description", "requirement", "semantic", "associated_element_id", "resolution"])

    @covers("Only Requirement Documents are read")
    def test_a_document_that_is_not_a_requirement_is_answered_not_a_requirement(self):
        self.w.put(AGENTIC, "notes", {"brique": {"kind": "document", "file": "document/notes.md", "ref": ""}, "objective": {"name": "notes"}}, "text")
        self.assertEqual(self.read([memory.ref_of(AGENTIC, "notes")], "full")["results"][0]["error"]["reason"], "not_a_requirement")

    @covers("A Requirement whose objective.requirement.state is not ready is never returned")
    def test_a_pending_requirement_is_never_returned_a_closed_one_is(self):
        self.branch(AGENTIC, "second")["state"] = "pending"
        self.assertEqual(self.read([self.two], "evocation")["results"][0]["error"]["reason"], "not_ready")
        self.branch(AGENTIC, "constraint_resolution_missing")["status"] = "obsolete"
        self.assertTrue(self.read([self.one], "evocation")["results"][0]["ok"])

    @covers("The substance is the file named by brique.file, resolved through read.document", "No persistent write, no LLM inference")
    def test_the_substance_comes_from_read_document_and_nothing_is_written(self):
        before = {k: json.dumps(v, sort_keys=True) for k, v in self.w.documents.items()}, self.w.substance(AGENTIC, "second")
        out = self.read([self.one, self.two, self.one], "description")
        self.assertEqual(out["total"], 3)                                                       # duplicates are answered once per occurrence
        self.assertEqual(self.caps(), ["read.meaning", "read.document"])                        # two calls for the Context, nothing else
        self.assertEqual(({k: json.dumps(v, sort_keys=True) for k, v in self.w.documents.items()}, self.w.substance(AGENTIC, "second")), before)

    @covers("A failure concerning one Requirement is reported in its own entry", "Only what the caller may read is returned")
    def test_one_bad_reference_does_not_hide_the_others(self):
        with open(self.w.path(AGENTIC, "document/second.requirement"), "w") as h:
            h.write("{not json")
        out = self.read([self.one, memory.ref_of(AGENTIC, "absent"), self.two, memory.ref_of("/root/nowhere", "x")], "evocation")
        self.assertEqual([r["ok"] for r in out["results"]], [True, False, False, False])
        self.assertEqual([r.get("error", {}).get("reason") for r in out["results"][1:]], ["not_found", "invalid_substance", "context_unreachable"])

    @covers("Fails with invalid when requirements is absent or empty")
    def test_a_malformed_request_is_invalid(self):
        for params in ({}, {"requirements": [], "depth": "full"}, {"requirements": [self.one], "depth": "summary"},
                       {"requirements": [{"ctx_id": AGENTIC, "element_kind": "matter", "name": "x"}], "depth": "full"}):
            with self.subTest(params=params):
                self.fails(lambda: asyncio.run(requirement_read.run(self.w.port(), params)), "invalid")


# ====================================================================================================== requirement.resolve
class RequirementResolveContract(Base):
    def setUp(self):
        super().setUp()
        self.emit(candidate())
        self.ref = memory.ref_of(AGENTIC, "constraint_resolution_missing")
        self.w.calls.clear()

    @covers("The status and the resolution are written together", "The resolution is written under objective.requirement.resolution",
            "candidate_hash, meaning, associated_element_id, state and the substance are never changed", "No LLM inference, no other write.",
            "The resolution records the assessment of the authorised architect")
    def test_an_open_requirement_is_closed_with_its_resolution_in_one_conditional_patch(self):
        before = dict(self.branch(AGENTIC, "constraint_resolution_missing")), self.w.substance(AGENTIC, "constraint_resolution_missing")
        out = self.resolve(self.ref, elements=[SOLVER, SOLVER])
        self.assertEqual(out, {"requirement": self.ref, "status": "satisfied", "resolved": True, "indexed": True})
        branch = self.branch(AGENTIC, "constraint_resolution_missing")
        self.assertEqual(branch["resolution"], {"description": "constraint.solve resolves explicit constraints.",
                                                "resolved_element_id": ["ctx:/root/shop:capacity:constraint.solve"]})
        self.assertEqual({k: v for k, v in branch.items() if k not in ("status", "resolution")}, {k: v for k, v in before[0].items() if k != "status"})
        self.assertEqual(self.w.substance(AGENTIC, "constraint_resolution_missing"), before[1])
        self.assertEqual(self.caps(), ["read.meaning", "edit.patch_meaning", "meaning.query"])
        self.assertNotIn("cognition", self.w.documents[(AGENTIC, "constraint_resolution_missing")]["objective"])

    def test_the_patch_tests_ready_and_open_before_it_writes(self):
        ops = requirement_resolve._operations("obsolete", {"description": "d", "resolved_element_id": []})
        self.assertEqual([(o["op"], o["path"][-1]) for o in ops], [("test", "state"), ("test", "status"), ("set", "status"), ("set", "resolution")])

    @covers("The resolution elements are checked as element_ref, not for their existence")
    def test_an_obsolete_requirement_needs_no_element_and_elements_need_not_be_projected(self):
        out = self.resolve(self.ref, status="obsolete", description="Planning moved to another instance.", elements=())
        self.assertEqual((out["status"], self.branch(AGENTIC, "constraint_resolution_missing")["resolution"]["resolved_element_id"]), ("obsolete", []))
        self.emit(candidate(name="other"))
        self.resolve(memory.ref_of(AGENTIC, "other"), elements=[{"ctx_id": "/root/shop", "element_kind": "capacity", "name": "not.built.yet"}])

    @covers("Only open -> satisfied and open -> obsolete are permitted", "conflict: the Requirement is already terminal")
    def test_a_closed_requirement_is_never_reopened_nor_moved(self):
        self.resolve(self.ref)
        self.fails(lambda: self.resolve(self.ref, status="obsolete", description="No longer needed."), "conflict")
        self.fails(lambda: self.resolve(self.ref, description="Another account."), "conflict")
        self.fails(lambda: self.resolve(self.ref, elements=()), "conflict")
        self.assertEqual(self.branch(AGENTIC, "constraint_resolution_missing")["status"], "satisfied")
        self.fails(lambda: asyncio.run(requirement_resolve.run(self.w.port(), {"requirement": self.ref, "status": "open",
                                                                              "resolution": {"description": "x"}})), "invalid")

    @covers("The same resolution again")
    def test_the_same_resolution_again_is_confirmed_without_a_write(self):
        self.resolve(self.ref)
        self.w.calls.clear()
        out = self.resolve(self.ref, elements=[SOLVER])
        self.assertEqual((out["resolved"], out["status"]), (False, "satisfied"))
        self.assertNotIn("edit.patch_meaning", self.caps())

    def test_a_resolution_lost_to_another_one_is_judged_on_the_descriptor_never_written_twice(self):
        def other(resolution):
            def land(d):
                d["objective"]["requirement"].update(status="satisfied", resolution=resolution)
            return land
        same = {"description": "constraint.solve resolves explicit constraints.", "resolved_element_id": ["ctx:/root/shop:capacity:constraint.solve"]}
        self.w.patch_races[AGENTIC] = {"constraint_resolution_missing": other(same)}
        self.assertEqual(self.resolve(self.ref)["resolved"], False)                            # the same resolution won: confirmed
        self.emit(candidate(name="raced"))
        self.w.patch_races[AGENTIC] = {"raced": other({"description": "Someone else.", "resolved_element_id": []})}
        self.fails(lambda: self.resolve(memory.ref_of(AGENTIC, "raced")), "conflict")          # another one won: a conflict
        self.assertEqual(self.branch(AGENTIC, "raced")["resolution"]["description"], "Someone else.")

    @covers("invalid: requirement not an element_ref of kind document")
    def test_a_malformed_resolution_is_invalid(self):
        run = lambda p: asyncio.run(requirement_resolve.run(self.w.port(), p))             # noqa: E731
        good = {"requirement": self.ref, "status": "satisfied", "resolution": {"description": "d", "elements": []}}
        for bad in ({}, dict(good, requirement={"ctx_id": AGENTIC, "element_kind": "capacity", "name": "x"}), dict(good, status="done"),
                    dict(good, resolution=None), dict(good, resolution={"description": " "}), dict(good, resolution={"description": "d", "elements": "x"}),
                    dict(good, resolution={"description": "d", "elements": [{"ctx_id": AGENTIC, "element_kind": "context", "name": "x"}]})):
            with self.subTest(bad=bad):
                self.fails(lambda: run(bad), "invalid")
        self.assertEqual(self.branch(AGENTIC, "constraint_resolution_missing")["status"], "open")

    @covers("not_found: the Requirement Document does not exist")
    def test_an_absent_requirement_or_context_is_not_found(self):
        self.fails(lambda: self.resolve(memory.ref_of(AGENTIC, "absent")), "not_found")
        self.fails(lambda: self.resolve(memory.ref_of("/root/nowhere", "x")), "not_found")

    @covers("not_a_requirement: the Document has no objective.requirement branch.")
    def test_a_document_that_is_not_a_requirement_is_refused(self):
        self.w.put(AGENTIC, "notes", {"brique": {"kind": "document", "file": "document/notes.md", "ref": ""}, "objective": {"name": "notes"}})
        self.fails(lambda: self.resolve(memory.ref_of(AGENTIC, "notes")), "invalid", "not_a_requirement")

    @covers("not_ready: the Requirement is pending.")
    def test_a_pending_requirement_is_not_resolved(self):
        self.branch(AGENTIC, "constraint_resolution_missing")["state"] = "pending"
        self.fails(lambda: self.resolve(self.ref), "refused", "not_ready")
        self.assertEqual(self.branch(AGENTIC, "constraint_resolution_missing")["status"], "open")

    @covers("refused: the caller may not edit the Document.", "The engine rights of the caller's route apply to the edit")
    def test_an_edit_the_engine_refuses_is_refused(self):
        self.w.refused_edits.add(AGENTIC)
        self.fails(lambda: self.resolve(self.ref, status="obsolete", description="d", elements=()), "refused")
        self.assertEqual(self.branch(AGENTIC, "constraint_resolution_missing")["status"], "open")

    def test_a_resolution_the_projection_does_not_show_yet_is_written_and_said_unindexed(self):
        requirement_resolve.INDEX_WAIT_S = 0.3
        self.addCleanup(setattr, requirement_resolve, "INDEX_WAIT_S", 5.0)
        self.w.index_lag.add((AGENTIC, "constraint_resolution_missing"))
        out = self.resolve(self.ref)
        self.assertEqual((out["resolved"], out["indexed"]), (True, False))
        self.assertEqual(self.branch(AGENTIC, "constraint_resolution_missing")["status"], "satisfied")


# ====================================================================================================== requirement.perceive
class RequirementPerceiveContract(Base):
    def setUp(self):
        super().setUp()
        # in /root/shop/orders: one associated with the solver, one only located there; in /root/billing: one associated across Contexts;
        # in /root/shop: one with no association
        self.emit(candidate("solver_needed", ORDERS, [SOLVER], {"cognition": {"reasoning": {"method": "constraint_resolution"}}}))
        self.emit(candidate("local_only", ORDERS, [], {"cognition": {"reasoning": {"method": "search"}}}))
        self.emit(candidate("billing_side", "/root/billing", [SOLVER, SETTINGS], {"execution": {"failure": "timeout"}}))
        self.emit(candidate("shop_wide", "/root/shop", [], {}))
        self.w.calls.clear()

    def names(self, out):
        return [(r["requirement"]["ctx_id"], r["requirement"]["name"]) for r in out["requirements"]]

    @covers("Situated and associative matches are united", "Associations cross Context boundaries", "Order is deterministic",
            "Requirements are deduplicated by architectural identity")
    def test_a_situation_unites_its_contexts_and_its_elements_in_a_stable_order(self):
        out = self.perceive(contexts=[ORDERS], elements=[SOLVER])
        self.assertEqual(self.names(out), [("/root/billing", "billing_side"), (ORDERS, "solver_needed"), (ORDERS, "local_only")])
        first = out["requirements"][1]
        self.assertEqual(first["matched_by"], {"context": True, "elements": [SOLVER], "semantic": False})
        self.assertEqual((first["status"], first["evocation"]), ("open", candidate("solver_needed")["evocation"]))
        self.assertEqual(out["requirements"][0]["matched_by"], {"context": False, "elements": [SOLVER], "semantic": False})

    def test_semantic_filters_restrict_the_union_or_search_alone(self):
        f = [{"path": "objective.requirement.meaning.cognition.reasoning.method", "op": "eq", "value": "constraint_resolution"}]
        self.assertEqual(self.names(self.perceive(contexts=[ORDERS], semantic_filters=f)), [(ORDERS, "solver_needed")])
        alone = self.perceive(semantic_filters=f)
        self.assertEqual((self.names(alone), alone["requirements"][0]["matched_by"]["semantic"]), ([(ORDERS, "solver_needed")], True))

    @covers("A situation with no Context, no element and no semantic filter is invalid", "invalid: empty situation without scope world")
    def test_an_empty_or_malformed_situation_is_invalid(self):
        for params in ({}, {"contexts": "x"}, {"contexts": ["shop"]}, {"elements": [{"ctx_id": "/root", "element_kind": "context", "name": "x"}]},
                       {"semantic_filters": [{"path": "objective.cognition.x", "op": "EQ", "value": "y"}]},
                       {"semantic_filters": [{"path": "objective.requirement.meaning.", "op": "EQ", "value": "y"}]},
                       {"semantic_filters": [{"path": "objective.requirement.meaning.a", "op": "GT", "value": "y"}]},
                       {"scope": "everything"}, {"contexts": [ORDERS], "context_mode": "deep"}, {"contexts": [ORDERS], "status": []},
                       {"contexts": [ORDERS], "status": ["closed"]}, {"contexts": [ORDERS], "limit": 0}, {"contexts": [ORDERS], "limit": 101},
                       {"contexts": [ORDERS], "max_report_bytes": 0}):
            with self.subTest(params=params):
                self.fails(lambda: self.perceive(**params), "invalid")

    @covers("With scope world")
    def test_the_world_scope_browses_every_accessible_requirement_of_the_status(self):
        out = self.perceive(scope="world")
        self.assertEqual(self.names(out), [("/root/billing", "billing_side"), ("/root/shop", "shop_wide"), (ORDERS, "local_only"), (ORDERS, "solver_needed")])
        self.assertTrue(all(r["matched_by"]["context"] for r in out["requirements"]))
        self.assertEqual(self.names(self.perceive(scope="world", contexts=["/root/shop"])), [("/root/shop", "shop_wide")])   # a situation narrows it

    def test_a_subtree_is_searched_only_when_asked(self):
        self.assertEqual(self.names(self.perceive(contexts=["/root/shop"])), [("/root/shop", "shop_wide")])
        self.assertEqual(len(self.perceive(contexts=["/root/shop"], context_mode="subtree")["requirements"]), 3)

    @covers("Only ready Requirements of a requested status are returned")
    def test_pending_and_closed_requirements_are_returned_only_as_asked(self):
        self.branch(ORDERS, "local_only")["state"] = "pending"
        self.assertEqual(self.names(self.perceive(contexts=[ORDERS])), [(ORDERS, "solver_needed")])
        self.resolve(memory.ref_of(ORDERS, "solver_needed"))
        self.assertEqual(self.names(self.perceive(contexts=[ORDERS])), [])
        closed = self.perceive(contexts=[ORDERS], status=["satisfied", "obsolete"])
        self.assertEqual([(r["requirement"]["name"], r["status"]) for r in closed["requirements"]], [("solver_needed", "satisfied")])

    def test_a_requirement_resolved_since_it_was_indexed_is_not_returned_with_a_stale_status(self):
        def close():                                                # the projection still says open; the descriptor is already closed
            self.branch(ORDERS, "solver_needed")["status"] = "satisfied"
        self.w.after_query = close
        self.assertEqual(self.names(self.perceive(contexts=[ORDERS])), [(ORDERS, "local_only")])

    @covers("Exclusions are applied before the limit and the size bound", "Truncation is reported, never presented as exhaustive")
    def test_exclusions_come_before_the_limit_and_a_cut_is_said(self):
        out = self.perceive(contexts=[ORDERS], elements=[SOLVER], exclude_requirements=[memory.ref_of("/root/billing", "billing_side")], limit=1)
        self.assertEqual((self.names(out), out["truncated"]), ([(ORDERS, "solver_needed")], True))
        whole = self.perceive(contexts=[ORDERS])
        self.assertFalse(whole["truncated"])
        small = self.perceive(contexts=[ORDERS], elements=[SOLVER], max_report_bytes=10)
        self.assertEqual((small["requirements"], small["truncated"]), ([], True))          # never an oversized first evocation

    @covers("The internal search examines at most a bounded number of candidates")
    def test_every_search_is_bounded_and_a_search_cut_at_its_bound_is_said(self):
        self.perceive(contexts=[ORDERS], elements=[SOLVER])
        queries = [c for c in self.w.calls if c[1] == "meaning.query"]
        self.assertEqual(len(queries), 2)                                                   # one per Context, one for all the elements together
        requirement_perceive.SCAN = 1
        self.addCleanup(setattr, requirement_perceive, "SCAN", 400)
        self.assertTrue(self.perceive(contexts=[ORDERS], limit=100)["truncated"])

    @covers("An inaccessible search or read is reported in unavailable")
    def test_a_search_or_a_read_that_fails_is_reported_unavailable_and_the_others_are_kept(self):
        out = self.perceive(contexts=["/root/nowhere", ORDERS])
        self.assertEqual((out["unavailable"][0]["kind"], len(out["requirements"])), ("context", 2))
        with open(self.w.path(ORDERS, "document/local_only.requirement"), "w") as h:
            h.write("")
        out = self.perceive(contexts=[ORDERS])
        self.assertEqual((self.names(out), out["unavailable"][0]["reason"]), ([(ORDERS, "solver_needed")], "invalid_substance"))

    @covers("Only evocations are returned; no persistent write, no LLM inference")
    def test_perception_writes_nothing_and_returns_only_evocations(self):
        before = json.dumps(sorted((k, v) for k, v in self.w.documents.items()), sort_keys=True)
        out = self.perceive(contexts=[ORDERS, "/root/billing"])
        self.assertEqual(json.dumps(sorted((k, v) for k, v in self.w.documents.items()), sort_keys=True), before)
        self.assertTrue(all(set(r) == {"requirement", "evocation", "status", "matched_by"} for r in out["requirements"]))
        self.assertFalse({"edit.create", "edit.patch_meaning", "meaning.update"} & set(self.caps()))

    @covers("The canonical identities of the elements are built by the same function as in requirement.emit")
    def test_perception_and_emission_agree_on_identities(self):
        stored = self.branch("/root/billing", "billing_side")["associated_element_id"]
        self.assertIn(memory.element_id(SETTINGS), stored)
        self.assertEqual(self.names(self.perceive(elements=[SETTINGS])), [("/root/billing", "billing_side")])


# ====================================================================================================== requirement.prepare
class RequirementPrepareContract(Base):
    def setUp(self):
        super().setUp()
        self.emit(candidate("solver_needed", ORDERS, [SOLVER]))
        self.emit(candidate("billing_side", "/root/billing", [SOLVER], {"execution": {"failure": "timeout"}}))
        self.emit(candidate("closed", ORDERS, []))
        self.resolve(memory.ref_of(ORDERS, "closed"))
        self.w.calls.clear()

    def prepare(self, **params):
        return asyncio.run(requirement_prepare.run(self.w.port(), params))

    @covers("No LLM inference is performed.", "No persistent Requirement is created.", "The intended Context and the proposed associated elements are explicit",
            "Existing Requirements are returned as evocations, through requirement.perceive with status open",
            "The requirement vocabulary is advisory and extensible", "The returned information respects applicable access policies.")
    def test_a_preparation_gives_the_disposition_the_schemas_the_vocabulary_and_the_open_requirements(self):
        out = self.prepare(context=ORDERS, elements=[SOLVER])
        self.assertEqual((out["context"], out["elements"]), (ORDERS, [SOLVER]))
        self.assertTrue(out["prompt"].startswith("You are preparing to record a Requirement."))
        self.assertIn("requirement", out["schema"])
        self.assertFalse(any(k.startswith("_") for k in json.dumps(out["schema"]).split('"') if k.startswith("_")))
        self.assertEqual(out["schema"]["associations"], {"schema_ref": "element_ref", "cardinality": "many"})
        self.assertIn("ctx_id", out["referenced_schemas"]["element_ref"])
        self.assertEqual(out["vocabulary"], {"cognition": {"reasoning": {"method": ["constraint_resolution"]}}, "execution": {"failure": ["timeout"]}})
        self.assertEqual([r["requirement"]["name"] for r in out["requirements"]], ["billing_side", "solver_needed"])   # the closed one is not there
        self.assertEqual(out["emit"], {"ref": "/root/agentic/requirement/requirement.emit", "target_type": "user"})
        self.assertNotIn("cognitive_vocabulary", out)
        self.assertFalse({"edit.create", "edit.patch_meaning", "meaning.update"} & set(self.caps()))

    @covers("An empty requirement vocabulary is a normal situation")
    def test_before_the_first_requirement_the_vocabulary_is_empty_not_an_error(self):
        self.w.documents.clear()
        out = self.prepare(context=ORDERS)
        self.assertEqual((out["vocabulary"], out["requirements"], out["unavailable"]), ({}, [], []))
        self.w.vocabulary_error = EngineError("unavailable", "busy", "engine busy")
        self.assertEqual(self.prepare(context=ORDERS)["unavailable"], [{"kind": "vocabulary", "reason": "busy"}])

    @covers("A bounded vocabulary or list of Requirements is reported as truncated")
    def test_a_large_vocabulary_or_list_is_cut_and_said_so(self):
        out = self.prepare(context=ORDERS, elements=[SOLVER], limit=1, vocabulary_bytes=5)
        self.assertEqual((out["vocabulary_truncated"], out["truncated"], len(out["requirements"])), (True, True, 1))

    @covers("invalid: context missing or not an absolute canonical path")
    def test_a_malformed_preparation_is_invalid(self):
        for params in ({}, {"context": "shop"}, {"context": "/root/shop", "elements": [{"ctx_id": "/root", "element_kind": "context", "name": "x"}]},
                       {"context": "/root/shop", "elements": "x"}):
            with self.subTest(params=params):
                self.fails(lambda: self.prepare(**params), "invalid")

    @covers("not_found: the disposition Matter or the requirement_candidate Schema is missing")
    def test_a_missing_disposition_or_schema_is_not_found(self):
        del self.w.matter_texts[("/root/agentic/prompt", "requirement_emit")]
        self.fails(lambda: self.prepare(context=ORDERS), "not_found")
        self.setUp()
        del self.w.schemas[(requirement.CONTEXT, "requirement_candidate")]
        self.fails(lambda: self.prepare(context=ORDERS), "not_found")


if __name__ == "__main__":
    unittest.main()
