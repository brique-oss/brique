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


class LogicValidateRuntimeUnavailableContract(PrologRuntimeUnavailableContract):
    CAPACITY_REF = '/root/reasoning/prolog/logic.validate'

    @covers({"id": "failure:dd4c6ebbb974", "description": "A missing Prolog runtime or an infrastructure failure is a technical error, not a diagnostic."}, capacity="/root/reasoning/prolog/logic.validate")
    async def test_validate_does_not_turn_missing_runtime_into_a_diagnostic(self):
        candidate = problem([atom("p", "a")], [], [atom("p", variable("X"))], ["X"])
        await self.assert_technical_failure("/root/reasoning/prolog/logic.validate", {"problem": candidate})


class LogicValidateContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/reasoning/prolog/logic.validate"
    INSTANCE_ROOT = INSTANCE_ROOT

    @covers(
        {"id": "morphing:841b94d1dd21", "description": "A candidate deductive problem becomes a validation report."},
        {"id": "invariants:f7e623fb0a9d", "description": "Validation never tests entailment: no query is run, nothing is derived or refuted."},
        {"id": "invariants:bfd70a116828", "description": "The candidate is never changed, completed or repaired."},
        {"id": "success:a52516636528", "description": "valid true: the candidate conforms to logical_deduction (L01-L10 of reasoning_prolog) and its terms were constructed by the engine without executing the query."},
    )
    async def test_valid_problem_is_reported_without_execution_or_mutation(self):
        candidate = problem([atom("parent", "a", "b")], [], [atom("parent", "a", variable("X"))], ["X"])
        before = copy.deepcopy(candidate)
        self.assertEqual(await self.call({"problem": candidate}), {"valid": True, "errors": []})
        self.assertEqual(candidate, before)
        self.assertFalse(any(item["kind"].startswith("matter_") for item in self.engine.observations))

    @covers(
        {"id": "invariants:9f6e3f9e2427", "description": "An invalid candidate is a normal result (valid false with its diagnostics), never a Brique error."},
        {"id": "invariants:dc2453c0d60e", "description": "Every diagnostic names its rule by a stable code (variable_in_fact, invalid_arity, inconsistent_arity, invalid_argument, unbound_conclusion_variable, unknown_return_variable, duplicate_return_variable, undefined_relation, empty_conditions, unsupported_construct, invalid_structure, resource_limit, compilation_failed) and points at the place in the candidate."},
    )
    async def test_invalid_candidate_returns_stable_located_diagnostics(self):
        candidate = problem([atom("p", "a")], [], [atom("missing", variable("X"))], ["X"])
        report = await self.call({"problem": candidate})
        self.assertFalse(report["valid"])
        self.assertEqual(report["errors"][0]["code"], "undefined_relation")
        self.assertTrue(report["errors"][0]["path"].startswith("/query/conditions/"))

    @covers(
        {"id": "invariants:af075cb1e708", "description": "Strings are data: no part of the candidate is ever read as source code."},
        {"id": "invariants:a13e91ba3dc5", "description": "No LLM, no Matter, nothing kept between calls."},
    )
    async def test_strings_are_inert_and_calls_keep_no_state(self):
        text = ":- halt."
        candidate = problem([atom("p", text)], [], [atom("p", variable("X"))], ["X"])
        self.assertTrue((await self.call({"problem": candidate}))["valid"])
        self.assertTrue((await self.call({"problem": candidate}))["valid"])
        self.assertFalse(any(item["kind"].startswith("matter_") for item in self.engine.observations))

    @covers({"id": "failure:6c0b1e79e8c0", "description": "invalid: problem is absent."})
    async def test_missing_problem_is_a_typed_error(self):
        response = await self.response({})
        self.assertEqual((response["status"], response["error"]["code"]), ("error", "invalid"))
