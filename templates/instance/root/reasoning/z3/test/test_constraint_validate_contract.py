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


class ConstraintValidateRuntimeUnavailableContract(Z3RuntimeUnavailableContract):
    CAPACITY_REF = '/root/reasoning/z3/constraint.validate'

    @covers({"id": "failure:7fc4b1b47812", "description": "A missing Z3 runtime or an infrastructure failure is a technical error, not a diagnostic."}, capacity="/root/reasoning/z3/constraint.validate")
    async def test_validate_does_not_turn_missing_runtime_into_a_diagnostic(self):
        await self.assert_technical_failure("/root/reasoning/z3/constraint.validate", {"problem": problem([], [])})


class ConstraintValidateContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/reasoning/z3/constraint.validate"
    INSTANCE_ROOT = INSTANCE_ROOT

    @covers(
        {"id": "morphing:e78d344d3b48", "description": "A candidate constraint problem becomes a validation report."},
        {"id": "invariants:9e77bdb1d0a6", "description": "Validation never checks satisfiability: no solver check is run, and incompatible constraints are a valid candidate."},
        {"id": "invariants:81d7720e7bb6", "description": "The candidate is never changed: no constraint is added, removed or changed to make it satisfiable."},
        {"id": "success:a43b0433f419", "description": "valid true: the candidate conforms to constraint_problem (Z01-Z14 of reasoning_z3) and its expressions were compiled to Z3 objects without a check."},
    )
    async def test_incompatible_but_well_formed_problem_is_valid_and_unchanged(self):
        candidate = problem([("x", "integer")], [
            constraint("lower", operation("greater_than", variable("x"), 1)),
            constraint("upper", operation("less_than", variable("x"), 0)),
        ])
        before = copy.deepcopy(candidate)
        self.assertEqual(await self.call({"problem": candidate}), {"valid": True, "errors": []})
        self.assertEqual(candidate, before)

    @covers(
        {"id": "invariants:9f6e3f9e2427", "description": "An invalid candidate is a normal result (valid false with its diagnostics), never a Brique error."},
        {"id": "invariants:fc21a2be040e", "description": "Every diagnostic names its rule by a stable code (duplicate_variable, unsupported_type, undefined_variable, unsupported_operator, invalid_arity, type_mismatch, non_boolean_constraint, non_numeric_objective, non_boolean_property, duplicate_constraint_id, nonlinear_expression, conflicting_resolution_modes, invalid_numeric_constant, unsupported_construct, invalid_structure, resource_limit, compilation_failed) and points at the place in the candidate."},
        {"id": "invariants:759ae5229eff", "description": "Types are checked before Z3 is reached: a Boolean is never a number, integers and reals mix only by explicit promotion."},
    )
    async def test_invalid_candidate_returns_stable_located_diagnostics(self):
        candidate = problem([("x", "integer"), ("flag", "boolean")], [
            constraint("missing", operation("greater_than", variable("y"), 1)),
            constraint("mixed", operation("equal", variable("x"), variable("flag"))),
        ])
        report = await self.call({"problem": candidate})
        self.assertFalse(report["valid"])
        self.assertEqual({error["code"] for error in report["errors"]}, {"undefined_variable", "type_mismatch"})
        self.assertTrue(all(error["path"].startswith("/constraints/") for error in report["errors"]))

    @covers({"id": "invariants:29aec4273096", "description": "Names are symbols: no part of the candidate is ever evaluated as code. No LLM, no Matter, nothing kept between calls."})
    async def test_arbitrary_names_are_inert_and_calls_keep_no_world_state(self):
        name = "__import__('os').system('false')"
        candidate = problem([(name, "integer")], [constraint("c", operation("equal", variable(name), 1))])
        self.assertTrue((await self.call({"problem": candidate}))["valid"])
        self.assertFalse(any(item["kind"].startswith("matter_") for item in self.engine.observations))

    @covers({"id": "failure:6c0b1e79e8c0", "description": "invalid: problem is absent."})
    async def test_missing_problem_is_a_typed_error(self):
        response = await self.response({})
        self.assertEqual((response["status"], response["error"]["code"]), ("error", "invalid"))
