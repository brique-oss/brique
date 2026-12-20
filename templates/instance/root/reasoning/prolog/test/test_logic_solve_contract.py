from __future__ import annotations

import asyncio
import copy
import json
import unittest
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngine


INSTANCE_ROOT = Path(__file__).resolve().parents[3]

if __package__:
    from ._prolog_contract_support import variable, atom, rule, problem, PrologRuntimeUnavailableContract
else:
    from _prolog_contract_support import variable, atom, rule, problem, PrologRuntimeUnavailableContract


class LogicSolveRuntimeUnavailableContract(PrologRuntimeUnavailableContract):
    CAPACITY_REF = '/root/reasoning/prolog/logic.solve'

    @covers({"id": "failure:68199647de57", "description": "A missing Prolog runtime or an infrastructure failure is a technical error, never an unknown or a false result."}, capacity="/root/reasoning/prolog/logic.solve")
    async def test_solve_does_not_turn_missing_runtime_into_a_logical_answer(self):
        candidate = problem([atom("p", "a")], [], [atom("p", variable("X"))], ["X"])
        await self.assert_technical_failure("/root/reasoning/prolog/logic.solve", {"problem": candidate})


class LogicSolveContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/reasoning/prolog/logic.solve"
    INSTANCE_ROOT = INSTANCE_ROOT

    def dependencies(self):
        facts = [atom("edge", "A", "B"), atom("edge", "B", "C"), atom("edge", "A", "C")]
        rules = [
            rule(atom("path", variable("X"), variable("Y")), atom("edge", variable("X"), variable("Y"))),
            rule(atom("path", variable("X"), variable("Y")), atom("edge", variable("X"), variable("Z")), atom("path", variable("Z"), variable("Y"))),
        ]
        return problem(facts, rules, [atom("path", "A", variable("R"))], ["R"])

    @covers(
        {"id": "morphing:e483bb019b94", "description": "A deductive problem becomes what its knowledge entails for its query (/root/reasoning/prolog/schema/logical_deduction_result)."},
        {"id": "invariants:a07fac2957ab", "description": "Answers are distinct projected tuples: duplicates of the projection are removed, not only duplicate derivations; at most max_solutions are returned, and reaching the limit is partial (solution_limit) unless the search establishes that no other tuple exists."},
        {"id": "invariants:8364c4ba9b5d", "description": "entailed is true once a witness is found, even in a partial result; false only after a complete search without witness; null otherwise. A false result means not derivable from the supplied knowledge, not false in the world."},
        {"id": "invariants:fdabd70ecc74", "description": "No order of the solutions is guaranteed or meaningful."},
        {"id": "success:02358a632e2c", "description": "completed: the search was exhausted and solutions are all the distinct answers; partial: what was found is sound and the cause is said."},
    )
    async def test_distinct_answers_and_solution_limit(self):
        complete = await self.call({"problem": self.dependencies(), "max_solutions": 10})
        self.assertEqual((complete["status"], complete["entailed"], complete["complete"]), ("completed", True, True))
        self.assertEqual({item["R"] for item in complete["solutions"]}, {"B", "C"})
        partial = await self.call({"problem": self.dependencies(), "max_solutions": 1})
        self.assertEqual((partial["status"], partial["entailed"], partial["complete"], partial["termination"]), ("partial", True, False, "solution_limit"))

    @covers({"id": "invariants:e34af2807027", "description": "An existential query (return empty) is answered by one witness: [{}], entailed true, complete true, termination exhausted; no witness after a complete search is [], entailed false."})
    async def test_existential_success_and_failure(self):
        yes = problem([atom("p", "a")], [], [atom("p", "a")])
        no = problem([atom("p", "a")], [], [atom("p", "b")])
        yes_result, no_result = await self.call({"problem": yes}), await self.call({"problem": no})
        self.assertEqual((yes_result["solutions"], yes_result["entailed"], yes_result["complete"]), ([{}], True, True))
        self.assertEqual((no_result["solutions"], no_result["entailed"], no_result["complete"]), ([], False, True))

    @covers({"id": "invariants:e59d9dede72f", "description": "Rules are evaluated with tabling: cycles, mutual recursion and a rule without a base fact terminate; the domain is finite (no function symbols)."})
    async def test_recursive_cycle_terminates(self):
        cyclic = problem(
            [atom("edge", "A", "B"), atom("edge", "B", "A")],
            [rule(atom("path", variable("X"), variable("Y")), atom("edge", variable("X"), variable("Y"))), rule(atom("path", variable("X"), variable("Y")), atom("edge", variable("X"), variable("Z")), atom("path", variable("Z"), variable("Y")))],
            [atom("path", "A", variable("R"))], ["R"],
        )
        result = await self.call({"problem": cyclic})
        self.assertTrue(result["complete"])
        self.assertEqual({item["R"] for item in result["solutions"]}, {"A", "B"})

    @covers({"id": "invariants:00bdecf55343", "description": "The problem never becomes source code: relations are values of a fixed engine, constants are typed (an injective encoding), strings are inert data."})
    async def test_strings_and_integers_remain_distinct_inert_values(self):
        candidate = problem([atom("n", "1"), atom("n", 1), atom("n", ":- halt.")], [], [atom("n", variable("X"))], ["X"])
        result = await self.call({"problem": candidate})
        self.assertEqual({json.dumps(item["X"]) for item in result["solutions"]}, {'"1"', '1', '":- halt."'})

    @covers(
        {"id": "invariants:6ef1140f13f8", "description": "The problem is validated independently (logic.validate's rules); an invalid one is answered invalid_problem with its diagnostics, entailed null, no solution, complete false, termination null, and nothing is searched."},
        {"id": "failure:1a092edbc30f", "description": "invalid: problem is absent, or max_solutions / timeout_ms is not a positive integer within its bound."},
    )
    async def test_invalid_problem_is_a_result_but_invalid_parameters_are_errors(self):
        invalid = problem([atom("p", "a")], [], [atom("missing", variable("X"))], ["X"])
        result = await self.call({"problem": invalid})
        self.assertEqual((result["status"], result["entailed"], result["solutions"], result["complete"]), ("invalid_problem", None, [], False))
        self.assertEqual((await self.response({}))["error"]["code"], "invalid")
        self.assertEqual((await self.response({"problem": invalid, "max_solutions": 0}))["error"]["code"], "invalid")

    @covers({"id": "invariants:16fe3f6f238c", "description": "Each call starts from an empty knowledge base and leaves nothing behind (clauses, tables, answers), on every path; concurrent calls never share a knowledge base. No LLM, no Matter."})
    async def test_concurrent_calls_are_isolated(self):
        async def solve(value):
            candidate = problem([atom("p", value)], [], [atom("p", variable("X"))], ["X"])
            return await self.call({"problem": candidate})

        results = await asyncio.gather(*(solve(f"v{index}") for index in range(4)))
        self.assertEqual([result["solutions"] for result in results], [[{"X": f"v{index}"}] for index in range(4)])
        self.assertFalse(any(item["kind"].startswith("matter_") for item in self.engine.observations))

    @covers({"id": "invariants:311da9785fa5", "description": "The deadline holds during the search itself, recursive and tabled computation included; an interrupted search returns only what it soundly found, partial, with termination timeout or resource_limit, and is never presented as complete."})
    async def test_deadline_interrupts_recursive_search_with_a_sound_partial_result(self):
        chain = [atom("edge", index, index + 1) for index in range(1500)]
        rules = [
            rule(atom("reach", variable("X"), variable("Y")), atom("edge", variable("X"), variable("Y"))),
            rule(atom("reach", variable("X"), variable("Y")), atom("reach", variable("X"), variable("Z")), atom("edge", variable("Z"), variable("Y"))),
        ]
        candidate = problem(chain, rules, [atom("reach", variable("X"), variable("Y"))], ["X", "Y"])
        result = await self.call({"problem": candidate, "timeout_ms": 1, "max_solutions": 10000})
        self.assertEqual((result["status"], result["complete"]), ("partial", False))
        self.assertIn(result["termination"], {"timeout", "resource_limit"})
