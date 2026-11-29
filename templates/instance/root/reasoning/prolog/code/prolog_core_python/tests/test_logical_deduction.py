# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""P01–P22 of reasoning_prolog.md (section 2.4), through the capacities logic.solve and logic.validate, against the real SWI-Prolog through Janus: result sets, never output order."""
import asyncio
import copy
import json
import os
import sys
import unittest
from unittest import mock

HERE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, HERE)
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "..", "..", "..", "..", "wrapper", "python", "lib")))   # the runtime library

from logic_solve import logic_solve  # noqa: E402
from logic_validate import logic_validate  # noqa: E402
from logical_deduction import prolog  # noqa: E402
from logical_deduction.validate import validate  # noqa: E402
from wrapper.errors import CapacityCallError  # noqa: E402


def V(name):
    return {"variable": name}


def A(relation, *arguments):
    return {"relation": relation, "arguments": list(arguments)}


def problem(facts=(), rules=(), conditions=(), returned=()):
    return {"facts": list(facts), "rules": list(rules), "query": {"conditions": list(conditions), "return": list(returned)}}


def rule(conclusion, *conditions):
    return {"conclusion": conclusion, "conditions": list(conditions)}


DEPENDS = [A("depends_on", "A", "B"), A("depends_on", "B", "C"), A("depends_on", "C", "D")]
REQUIRES = [rule(A("requires", V("X"), V("Y")), A("depends_on", V("X"), V("Y"))),
            rule(A("requires", V("X"), V("Y")), A("depends_on", V("X"), V("Z")), A("requires", V("Z"), V("Y")))]


def solve(p, **params):
    return asyncio.run(logic_solve(dict(params, problem=p)))


def check(p):
    return asyncio.run(logic_validate({"problem": p}))


def answers(out, name):
    return sorted(json.dumps(s[name]) for s in out["solutions"])


def codes(report):
    return [e["code"] for e in report["errors"]]


class Resolution(unittest.TestCase):
    def test_p01_a_fact_query_succeeds(self):
        out = solve(problem([A("p", "a")], [], [A("p", "a")]))
        self.assertEqual((out["status"], out["entailed"], out["solutions"], out["complete"], out["termination"]),
                         ("completed", True, [{}], True, "exhausted"))

    def test_p02_another_constant_of_a_defined_relation_is_a_complete_false(self):
        out = solve(problem([A("p", "a")], [], [A("p", "b")]))
        self.assertEqual((out["status"], out["entailed"], out["solutions"], out["complete"]), ("completed", False, [], True))

    def test_p03_a_simple_rule(self):
        out = solve(problem([A("parent", "ann", "bob")], [rule(A("ancestor", V("X"), V("Y")), A("parent", V("X"), V("Y")))],
                            [A("ancestor", "ann", V("W"))], ["W"]))
        self.assertEqual(out["solutions"], [{"W": "bob"}])

    def test_p04_a_conjunction_joins(self):
        facts = [A("parent", "ann", "bob"), A("parent", "bob", "cid"), A("parent", "bob", "dan")]
        r = rule(A("grandparent", V("X"), V("Z")), A("parent", V("X"), V("Y")), A("parent", V("Y"), V("Z")))
        out = solve(problem(facts, [r], [A("grandparent", "ann", V("G"))], ["G"]))
        self.assertEqual(answers(out, "G"), ['"cid"', '"dan"'])

    def test_p05_alternative_rules(self):
        facts = [A("cat", "tom"), A("dog", "rex")]
        rules = [rule(A("pet", V("X")), A("cat", V("X"))), rule(A("pet", V("X")), A("dog", V("X")))]
        out = solve(problem(facts, rules, [A("pet", V("P"))], ["P"]))
        self.assertEqual(answers(out, "P"), ['"rex"', '"tom"'])

    def test_p06_the_transitive_fixture(self):
        out = solve(problem(DEPENDS, REQUIRES, [A("requires", "A", V("Resource"))], ["Resource"]))
        self.assertEqual((answers(out, "Resource"), out["complete"], out["entailed"]), (['"B"', '"C"', '"D"'], True, True))

    def test_p07_a_cycle_terminates_and_a_is_reachable_from_itself(self):
        edges = [A("depends_on", "A", "B"), A("depends_on", "B", "C"), A("depends_on", "C", "A"), A("depends_on", "B", "D")]
        out = solve(problem(edges, REQUIRES, [A("requires", "A", V("R"))], ["R"]))
        self.assertEqual((answers(out, "R"), out["complete"]), (['"A"', '"B"', '"C"', '"D"'], True))

    def test_p08_recursion_without_a_seed_completes_with_no_answer(self):
        out = solve(problem([A("q", "a")], [rule(A("p", V("X")), A("p", V("X")))], [A("p", V("X"))], ["X"]))
        self.assertEqual((out["status"], out["entailed"], out["solutions"], out["complete"]), ("completed", False, [], True))

    def test_p09_several_returned_variables(self):
        out = solve(problem(DEPENDS, REQUIRES, [A("requires", V("X"), V("Y"))], ["X", "Y"]))
        pairs = sorted((s["X"], s["Y"]) for s in out["solutions"])
        self.assertEqual(pairs, [("A", "B"), ("A", "C"), ("A", "D"), ("B", "C"), ("B", "D"), ("C", "D")])

    def test_p10_projected_duplicates_are_deduplicated(self):
        facts = [A("owns", "ann", "car"), A("owns", "ann", "bike"), A("owns", "bob", "car")]
        out = solve(problem(facts, [], [A("owns", V("Who"), V("What"))], ["Who"]))
        self.assertEqual(answers(out, "Who"), ['"ann"', '"bob"'])

    def test_p11_existential_success_and_failure(self):
        yes = solve(problem(DEPENDS, REQUIRES, [A("requires", "A", V("Z"))], []))
        no = solve(problem(DEPENDS, REQUIRES, [A("requires", "D", V("Z"))], []))
        self.assertEqual((yes["solutions"], yes["entailed"], yes["complete"]), ([{}], True, True))
        self.assertEqual((no["solutions"], no["entailed"], no["complete"]), ([], False, True))

    def test_p16_the_solution_limit_makes_a_partial_answer(self):
        out = solve(problem(DEPENDS, REQUIRES, [A("requires", "A", V("R"))], ["R"]), max_solutions=2)
        self.assertEqual((out["status"], len(out["solutions"]), out["complete"], out["termination"], out["entailed"]),
                         ("partial", 2, False, "solution_limit", True))
        exact = solve(problem(DEPENDS, REQUIRES, [A("requires", "A", V("R"))], ["R"]), max_solutions=3)
        self.assertEqual((exact["status"], exact["complete"]), ("completed", True))      # the lookahead establishes completeness

    def test_p17_a_forced_deadline_interrupts_and_cleans_up(self):
        chain = [A("e", i, i + 1) for i in range(1500)]
        rules = [rule(A("r", V("X"), V("Y")), A("e", V("X"), V("Y"))), rule(A("r", V("X"), V("Y")), A("r", V("X"), V("Z")), A("e", V("Z"), V("Y")))]
        out = solve(problem(chain, rules, [A("r", V("X"), V("Y"))], ["X", "Y"]), timeout_ms=1, max_solutions=10000)
        self.assertEqual((out["status"], out["complete"], out["termination"]), ("partial", False, "timeout"))
        after = solve(problem([A("p", "a")], [], [A("p", V("X"))], ["X"]))               # nothing of the interrupted call survives
        self.assertEqual(after["solutions"], [{"X": "a"}])

    def test_p18_sequential_calls_are_isolated(self):
        solve(problem([A("p", "a")], [], [A("p", V("X"))], ["X"]))
        out = solve(problem([A("p", "b")], [], [A("p", V("X"))], ["X"]))
        self.assertEqual(out["solutions"], [{"X": "b"}])

    def test_p19_concurrent_calls_are_isolated(self):
        async def both():
            return await asyncio.gather(*[logic_solve({"problem": problem([A("p", f"k{i}")], [], [A("p", V("X"))], ["X"])}) for i in range(8)])
        outs = asyncio.run(both())
        self.assertEqual([o["solutions"] for o in outs], [[{"X": f"k{i}"}] for i in range(8)])

    def test_p21_the_same_variable_name_is_local_to_its_rule(self):
        facts = [A("a", "1x"), A("b", "2y")]
        rules = [rule(A("from_a", V("X")), A("a", V("X"))), rule(A("from_b", V("X")), A("b", V("X")))]
        out = solve(problem(facts, rules, [A("from_a", V("X")), A("from_b", V("Y"))], ["X", "Y"]))
        self.assertEqual(out["solutions"], [{"X": "1x", "Y": "2y"}])

    def test_p15_inert_strings_and_typed_integers(self):
        weird = ["x'). halt. %", 'he said "hi"', "X", "member(A,B)", ":- shell(rm)", "1"]
        facts = [A("n", w) for w in weird] + [A("n", 1)]
        out = solve(problem(facts, [], [A("n", V("C"))], ["C"]))
        self.assertEqual(sorted(json.dumps(s["C"]) for s in out["solutions"]), sorted(json.dumps(w) for w in weird + [1]))
        typed = solve(problem([A("n", 1)], [], [A("n", "1")]))
        self.assertEqual(typed["entailed"], False)                                       # the integer 1 is not the string "1"


class Validation(unittest.TestCase):
    def test_p12_an_undefined_relation(self):
        self.assertEqual(codes(validate(problem([A("p", "a")], [], [A("q", V("X"))], ["X"]))), ["undefined_relation"])

    def test_p13_an_unbound_conclusion_variable(self):
        report = validate(problem([A("p", "a")], [rule(A("r", V("X"), V("Y")), A("p", V("X")))], [A("r", V("A"), V("B"))], ["A"]))
        self.assertEqual(report["errors"][0]["code"], "unbound_conclusion_variable")
        self.assertEqual(report["errors"][0]["path"], "/rules/0/conclusion/arguments/1")

    def test_p14_an_inconsistent_arity(self):
        self.assertIn("inconsistent_arity", codes(validate(problem([A("p", "a"), A("p", "a", "b")], [], [A("p", V("X"))], ["X"]))))

    def test_p20_validation_runs_no_query(self):
        with mock.patch.object(prolog, "_search", side_effect=AssertionError("a query ran")):
            self.assertEqual(check(problem(DEPENDS, REQUIRES, [A("requires", "A", V("R"))], ["R"])), {"valid": True, "errors": []})

    def test_p22_no_arbitrary_executable_input(self):
        for bad in (problem([A("p", {"prolog": "halt."})], [], [A("p", V("X"))], ["X"]),
                    {"facts": [], "rules": [], "query": {"conditions": [A("p", V("X"))], "return": []}, "source": "halt."},
                    problem([{"relation": "p", "arguments": ["a"], "code": "halt."}], [], [A("p", "a")])):
            with self.subTest(bad=bad):
                report = validate(bad)
                self.assertFalse(report["valid"])
                self.assertTrue(set(codes(report)) & {"unsupported_construct", "invalid_structure"})

    def test_the_other_invariants(self):
        cases = [
            (problem([A("p", V("X"))], [], [A("p", "a")]), "variable_in_fact"),
            (problem([A("p")], [], [A("p", V("X"))], ["X"]), "invalid_arity"),
            (problem([A("p", 1.5)], [], [A("p", V("X"))], ["X"]), "invalid_argument"),
            (problem([A("p", True)], [], [A("p", V("X"))], ["X"]), "invalid_argument"),
            (problem([A("p", "a")], [], [A("p", V("X"))], ["Y"]), "unknown_return_variable"),
            (problem([A("p", "a")], [], [A("p", V("X"))], ["X", "X"]), "duplicate_return_variable"),
            (problem([A("p", "a")], [rule(A("q", "a"))], [A("q", "a")]), "empty_conditions"),
            (problem([A("p", "a")], [], []), "empty_conditions"),
            ({"facts": [], "rules": []}, "invalid_structure"),
        ]
        for bad, code in cases:
            with self.subTest(code=code):
                self.assertIn(code, codes(validate(bad)))

    def test_the_candidate_is_never_changed(self):
        p = problem(DEPENDS, REQUIRES, [A("requires", "A", V("R"))], ["R"])
        before = copy.deepcopy(p)
        check(p)
        solve(p)
        self.assertEqual(p, before)

    def test_an_invalid_candidate_is_a_normal_result_of_solve(self):
        out = solve(problem([A("p", "a")], [], [A("q", V("X"))], ["X"]))
        self.assertEqual((out["status"], out["entailed"], out["solutions"], out["complete"], out["termination"], codes(out)),
                         ("invalid_problem", None, [], False, None, ["undefined_relation"]))

    def test_malformed_parameters_are_refused(self):
        p = problem([A("p", "a")], [], [A("p", "a")])
        for params in ({"max_solutions": 0}, {"max_solutions": True}, {"timeout_ms": -1}, {"timeout_ms": 10 ** 9}, {}):
            with self.subTest(params=params):
                with self.assertRaises(CapacityCallError) as caught:
                    asyncio.run(logic_solve(dict(params, problem=p) if params else {}))
                self.assertEqual(caught.exception.code, "invalid")


if __name__ == "__main__":
    unittest.main()
