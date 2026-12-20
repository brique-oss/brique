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
    from ._z3_contract_support import variable, operation, constraint, problem, Z3RuntimeUnavailableContract
else:
    from _z3_contract_support import variable, operation, constraint, problem, Z3RuntimeUnavailableContract


class ConstraintSolveRuntimeUnavailableContract(Z3RuntimeUnavailableContract):
    CAPACITY_REF = '/root/reasoning/z3/constraint.solve'

    @covers({"id": "failure:0617c428fed9", "description": "A missing Z3 runtime or an infrastructure failure is a technical error, never unknown or unsat."}, capacity="/root/reasoning/z3/constraint.solve")
    async def test_solve_does_not_turn_missing_runtime_into_a_logical_answer(self):
        await self.assert_technical_failure("/root/reasoning/z3/constraint.solve", {"problem": problem([], [])})


class ConstraintSolveContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/reasoning/z3/constraint.solve"
    INSTANCE_ROOT = INSTANCE_ROOT

    @covers(
        {"id": "morphing:62580a327010", "description": "A constraint problem becomes what can be established about it (/root/reasoning/z3/schema/constraint_problem_result)."},
        {"id": "invariants:a2a70503f023", "description": "The mode comes from the substance: nonempty objectives is optimization, a property is verification, otherwise satisfiability."},
        {"id": "invariants:93b3b8b342b9", "description": "Satisfiability: sat returns one witness model, unsat returns no model and the ids of a jointly inconsistent subset of the constraints when Z3 gives one (never manufactured, no minimality claimed)."},
        {"id": "success:908b0ba2f467", "description": "The status says what was established about the formalized input only, never about the world beyond it."},
    )
    async def test_satisfiability_returns_witness_or_unsat_core(self):
        sat = problem([("x", "integer")], [constraint("eq", operation("equal", variable("x"), 4))])
        self.assertEqual((await self.call({"problem": sat}))["model"], {"x": 4})
        unsat = problem([("x", "integer")], [
            constraint("low", operation("greater_than", variable("x"), 4)),
            constraint("high", operation("less_than", variable("x"), 2)),
        ])
        result = await self.call({"problem": unsat})
        self.assertEqual((result["status"], result["model"]), ("unsat", None))
        self.assertTrue(set(result["unsat_core"]) <= {"low", "high"})

    @covers({"id": "invariants:2b432c27357c", "description": "Verification: the constraints are checked alone first; inconsistent constraints are inconsistent_assumptions, never verified; then constraints and the negation of the property: unsat is verified, sat is a counterexample whose model satisfies the constraints and not the property. The property is never added to the constraints."})
    async def test_verification_distinguishes_proof_counterexample_and_bad_assumptions(self):
        base = problem([("x", "integer")], [constraint("eq", operation("equal", variable("x"), 4))])
        verified = await self.call({"problem": {**base, "property": operation("greater_or_equal", variable("x"), 4)}})
        counterexample = await self.call({"problem": {**base, "property": operation("greater_than", variable("x"), 4)}})
        inconsistent = problem([("x", "integer")], [constraint("a", operation("greater_than", variable("x"), 4)), constraint("b", operation("less_than", variable("x"), 2))], property=operation("equal", variable("x"), 0))
        inconsistent_result = await self.call({"problem": inconsistent})
        self.assertEqual((verified["status"], counterexample["status"], inconsistent_result["status"]), ("verified", "counterexample", "inconsistent_assumptions"))

    @covers(
        {"id": "invariants:24fc752a5fbd", "description": "Optimization: lexicographic in the order of the objectives; a finite optimum is reported optimal only when a returned model satisfies the constraints and attains it exactly; an unbounded objective is unbounded, a supremum or infimum not attained is bound_not_attained, and no lower-priority value is presented as part of a global optimum after such an objective; an unclear classification is unknown."},
        {"id": "invariants:8ebfde14aa52", "description": "Values are exact: integers, Booleans, and every real as a reduced rational; bounds are exact, infinite, or a finite part with an infinitesimal one, never an achievable value; nothing passes through a float."},
    )
    async def test_optimization_reports_exact_optimum_and_unboundedness(self):
        bounded = problem([("x", "real")], [constraint("cap", operation("less_or_equal", variable("x"), {"rational": "3/2"}))], objectives=[{"direction": "maximize", "expression": variable("x")}])
        optimal = await self.call({"problem": bounded})
        self.assertEqual((optimal["status"], optimal["model"]["x"]), ("optimal", {"rational": "3/2"}))
        unbounded = problem([("x", "real")], [], objectives=[{"direction": "maximize", "expression": variable("x")}])
        self.assertEqual((await self.call({"problem": unbounded}))["status"], "unbounded")

    @covers(
        {"id": "invariants:14d513ba94b3", "description": "The problem is validated independently (constraint.validate's rules); an invalid one is answered invalid_problem with its diagnostics, mode null, and nothing is checked."},
        {"id": "failure:3369fc20eecf", "description": "invalid: problem is absent, or timeout_ms is not a positive integer within its bound."},
    )
    async def test_invalid_problem_is_a_result_but_invalid_parameters_are_errors(self):
        invalid = problem([("x", "integer")], [constraint("c", operation("equal", variable("missing"), 1))])
        result = await self.call({"problem": invalid})
        self.assertEqual((result["status"], result["mode"]), ("invalid_problem", None))
        self.assertEqual((await self.response({}))["error"]["code"], "invalid")
        self.assertEqual((await self.response({"problem": invalid, "timeout_ms": 0}))["error"]["code"], "invalid")

    @covers({"id": "invariants:6abd26cfb703", "description": "Each call uses a fresh Z3 context, solver and optimizer and keeps nothing; concurrent calls never share them. No LLM, no Matter."})
    async def test_concurrent_calls_are_isolated(self):
        async def solve(value):
            candidate = problem([("x", "integer")], [constraint("eq", operation("equal", variable("x"), value))])
            return await self.call({"problem": candidate})

        results = await asyncio.gather(*(solve(value) for value in range(4)))
        self.assertEqual([result["model"] for result in results], [{"x": value} for value in range(4)])
        self.assertFalse(any(item["kind"].startswith("matter_") for item in self.engine.observations))

    @covers({"id": "invariants:613202aa188c", "description": "One deadline covers compilation, every check and the result: each check receives the remaining budget; an interrupted or inconclusive check is unknown, never turned into a logical answer."})
    async def test_deadline_returns_unknown_instead_of_a_logical_answer(self):
        size = 60
        variables = [(f"x{i}", "integer") for i in range(size)]
        constraints = [
            constraint(f"range{i}", operation("and", operation("greater_or_equal", variable(f"x{i}"), 0), operation("less_than", variable(f"x{i}"), size - 1)))
            for i in range(size)
        ]
        constraints.extend(
            constraint(f"distinct{i}_{j}", operation("not_equal", variable(f"x{i}"), variable(f"x{j}")))
            for i in range(size) for j in range(i + 1, size)
        )
        result = await self.call({"problem": problem(variables, constraints), "timeout_ms": 50})
        self.assertEqual(result["status"], "unknown")
        self.assertTrue(result["reason"])
