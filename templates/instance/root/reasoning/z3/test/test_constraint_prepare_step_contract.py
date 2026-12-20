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


class ConstraintPrepareStepContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/reasoning/z3/constraint.prepare_step"
    INSTANCE_ROOT = INSTANCE_ROOT

    def task(self, **changes):
        return {"problem": "Allocate units", "objective": "Maximize x", "evaluation": False, **changes}

    def candidate(self):
        return problem([("x", "integer")], [constraint("eq", operation("equal", variable("x"), 4))])

    @covers(
        {"id": "morphing:151972e171b5", "description": "The outcome of one preparation step becomes the next step, or the preparation result (/root/reasoning/z3/schema/constraint_problem_preparation)."},
        {"id": "invariants:8e597ff9e406", "description": "Deterministic and stateless: the next step depends only on the event and the state given; nothing is kept between calls, no LLM is asked, no Matter is written."},
        {"id": "invariants:5c70050f927b", "description": "begin checks the task deterministically: problem and objective nonempty strings, knowledge an object (default {}), evaluation a boolean (default false: the evaluation is off unless asked), max_corrections an integer from 0 to 5 (default 2), no other field."},
        {"id": "success:086b93b39a67", "description": "phase is the next step of the preparation, with its data; phase done carries the one result message for the caller."},
    )
    async def test_begin_is_deterministic_and_stateless(self):
        params = {"event": "begin", "message": {"from": "continuity:p", "content": self.task()}}
        first, second = await self.call(params), await self.call(params)
        self.assertEqual(first, second)
        self.assertEqual(first["phase"], "formalize")
        self.assertFalse(any(item["kind"].startswith("matter_") for item in self.engine.observations))

    @covers(
        {"id": "invariants:6103a4a5f94a", "description": "A formalized candidate is decoded once, deterministically, from its JSON text, an explicit null objectives or property removed (the canonical solver input omits them): malformed text is a correctable diagnostic (invalid_candidate_json), never reconstructed."},
        {"id": "invariants:c91b341d1a99", "description": "A valid candidate is ready at once when evaluation is disabled (evaluation skipped), and goes to evaluation otherwise; an invalid one is corrected from its validation diagnostics."},
        {"id": "invariants:57d07516bf29", "description": "The result never calls a solver and never changes the task to obtain a candidate."},
    )
    async def test_valid_candidate_finishes_without_solving(self):
        begin = await self.call({"event": "begin", "message": {"from": "continuity:p", "content": self.task()}})
        formalized = await self.call({"event": "formalized", "state": begin["state"], "output": {"status": "formalized", "candidate_json": json.dumps(self.candidate()), "issues": []}})
        done = await self.call({"event": "validated", "state": formalized["state"], "validation": {"valid": True, "errors": []}})
        result = done["messages"][0]["content"]
        self.assertEqual((done["phase"], result["status"], result["formalization"], result["evaluation"]["status"]), ("done", "ready", self.candidate(), "skipped"))

    @covers(
        {"id": "invariants:d4090a0f32f1", "description": "A formalizer output that is not formalized ends the preparation with its own status (insufficient_information, ambiguous or unsupported) and its issues; formalization is null."},
        {"id": "failure:090fb0057367", "description": "invalid: an unknown event, a missing parameter of the event, or a task that does not conform to constraint_problem_task."},
        {"id": "failure:6f1fe8f42d53", "description": "invalid: an inconsistent formalizer output (formalized without candidate, a blockage without issue, an unknown status) or evaluator output (accepted with issues, correction_required or blocked without issue, blocked without a blocking issue, an unknown status): an output contract failure, never an acceptance."},
    )
    async def test_blockage_is_a_result_but_bad_events_and_envelopes_are_errors(self):
        begin = await self.call({"event": "begin", "message": {"from": "continuity:p", "content": self.task()}})
        blocked = await self.call({"event": "formalized", "state": begin["state"], "output": {"status": "ambiguous", "candidate_json": None, "issues": [{"description": "unclear"}]}})
        self.assertEqual((blocked["phase"], blocked["messages"][0]["content"]["status"]), ("done", "ambiguous"))
        self.assertEqual((await self.response({"event": "unknown"}))["status"], "error")
        bad = {"event": "formalized", "state": begin["state"], "output": {"status": "formalized", "candidate_json": None, "issues": []}}
        self.assertEqual((await self.response(bad))["status"], "error")

    @covers(
        {"id": "invariants:8fd137358b3e", "description": "accepted makes the current candidate ready; correction_required is corrected from the evaluator's issues; blocked ends the preparation with the status of its most binding issue (missing_information, then ambiguity, then schema_limitation), all its issues kept."},
        {"id": "invariants:bbf4c6dc5146", "description": "Corrections share one budget across validation and evaluation: after attempt max_corrections, a candidate that is still not accepted ends in correction_limit with formalization null and its last diagnostics."},
        {"id": "invariants:0427793cf36b", "description": "A judgement only ever applies to the candidate it judged: each correction resets the validation and the evaluation of the revised candidate."},
    )
    async def test_evaluation_outcomes_share_the_correction_budget_and_never_leak(self):
        async def ready_to_evaluate(max_corrections=2):
            begin = await self.call({"event": "begin", "message": {"from": "continuity:p", "content": self.task(evaluation=True, max_corrections=max_corrections)}})
            formalized = await self.call({"event": "formalized", "state": begin["state"], "output": {"status": "formalized", "candidate_json": json.dumps(self.candidate()), "issues": []}})
            return await self.call({"event": "validated", "state": formalized["state"], "validation": {"valid": True, "errors": []}})

        accepted = await ready_to_evaluate()
        accepted = await self.call({"event": "evaluated", "state": accepted["state"], "output": {"status": "accepted", "issues": []}})
        self.assertEqual((accepted["phase"], accepted["messages"][0]["content"]["status"]), ("done", "ready"))

        blocked = await ready_to_evaluate()
        issues = [{"kind": "schema_limitation", "description": "outside fragment"}, {"kind": "missing_information", "description": "missing fact"}]
        blocked = await self.call({"event": "evaluated", "state": blocked["state"], "output": {"status": "blocked", "issues": issues}})
        result = blocked["messages"][0]["content"]
        self.assertEqual((result["status"], result["issues"]), ("insufficient_information", issues))

        exhausted = await ready_to_evaluate(max_corrections=0)
        exhausted = await self.call({"event": "evaluated", "state": exhausted["state"], "output": {"status": "correction_required", "issues": [{"kind": "incorrect_objective", "description": "revise"}]}})
        result = exhausted["messages"][0]["content"]
        self.assertEqual((result["status"], result["formalization"]), ("correction_limit", None))

        correcting = await ready_to_evaluate(max_corrections=1)
        correcting = await self.call({"event": "evaluated", "state": correcting["state"], "output": {"status": "correction_required", "issues": [{"kind": "missing_constraint", "description": "revise"}]}})
        self.assertEqual(correcting["phase"], "formalize")
        revised = await self.call({"event": "formalized", "state": correcting["state"], "output": {"status": "formalized", "candidate_json": json.dumps(self.candidate()), "issues": []}})
        self.assertEqual(revised["phase"], "validate")
        self.assertIsNone(revised["state"]["evaluation"])
