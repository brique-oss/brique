# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""The deterministic part of CP01-CP20 (reasoning_prolog.md, section 6.3): the transitions of constraint.prepare_step, with the
formalizer and evaluator outputs given as the model would. The inferences themselves are qualified on the instance."""
import asyncio
import json
import os
import sys
import unittest

HERE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, HERE)
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "..", "..", "..", "..", "wrapper", "python", "lib")))

from constraint_prepare_step import constraint_prepare_step  # noqa: E402
from constraint_validate import constraint_validate  # noqa: E402
from wrapper.errors import CapacityCallError  # noqa: E402

TASK = {"problem": "Distribute 100 indivisible units between A and B; A gets at least 30 and B at least 50.", "objective": "Maximize what A gets.", "evaluation": True}
GOOD = {"variables": [{"name": "a", "type": "integer"}, {"name": "b", "type": "integer"}],
        "constraints": [{"id": "total", "expression": {"operator": "equal", "arguments": [{"operator": "add", "arguments": [{"variable": "a"}, {"variable": "b"}]}, 100]}},
                        {"id": "minimum_a", "expression": {"operator": "greater_or_equal", "arguments": [{"variable": "a"}, 30]}},
                        {"id": "minimum_b", "expression": {"operator": "greater_or_equal", "arguments": [{"variable": "b"}, 50]}}],
        "objectives": [{"direction": "maximize", "expression": {"variable": "a"}}]}
BAD = {"variables": [{"name": "a", "type": "integer"}], "constraints": [{"id": "c", "expression": {"operator": "greater_than", "arguments": [{"variable": "quantity_b"}, 1]}}]}


def run(**params):
    return asyncio.run(constraint_prepare_step(params))


def formalized(candidate):
    return {"status": "formalized", "candidate_json": json.dumps(candidate), "issues": []}


def issue(kind=None, description="d"):
    out = {"description": description, "source": None, "path": None, "impact": None}
    if kind:
        out["kind"] = kind
    return out


class Driver:
    """Plays the plan of constraint.prepare: the inferences are given, the validation is the real constraint.validate."""

    def __init__(self, task, formalizer, evaluator=()):
        self.formalizer, self.evaluator, self.inferences = list(formalizer), list(evaluator), 0
        self.step = run(event="begin", message={"from": "continuity:parent", "content": task})

    def play(self, cap=20):
        for _ in range(cap):
            phase = self.step["phase"]
            if phase == "done":
                return self.step["messages"][0]
            if phase == "formalize":
                self.inferences += 1
                self.step = run(event="formalized", state=self.step["state"], output=self.formalizer.pop(0))
            elif phase == "validate":
                report = asyncio.run(constraint_validate({"problem": self.step["candidate"]}))
                self.step = run(event="validated", state=self.step["state"], validation=report)
            elif phase == "evaluate":
                self.inferences += 1
                self.step = run(event="evaluated", state=self.step["state"], output=self.evaluator.pop(0))
        raise AssertionError("the plan did not end")


class Preparation(unittest.TestCase):
    def test_the_evaluation_is_off_by_default(self):
        task = {k: v for k, v in TASK.items() if k != "evaluation"}
        d = Driver(task, [formalized(GOOD)])
        result = d.play()["content"]
        self.assertEqual((result["status"], result["evaluation"]["status"], d.inferences), ("ready", "skipped", 1))

    def test_cp01_valid_without_evaluation_is_ready_after_one_inference(self):
        d = Driver(dict(TASK, evaluation=False), [formalized(GOOD)])
        message = d.play()
        result = message["content"]
        self.assertEqual((message["to"], message["kind"]), ("continuity:parent", "user"))
        self.assertEqual((result["status"], result["formalization"], result["evaluation"]["status"], result["corrections"], d.inferences),
                         ("ready", GOOD, "skipped", 0, 1))

    def test_cp02_valid_and_accepted_is_ready_after_two_inferences(self):
        d = Driver(TASK, [formalized(GOOD)], [{"status": "accepted", "issues": []}])
        result = d.play()["content"]
        self.assertEqual((result["status"], result["evaluation"], result["validation"]["valid"], d.inferences),
                         ("ready", {"performed": True, "status": "accepted", "issues": []}, True, 2))

    def test_cp03_an_invalid_candidate_is_corrected_from_the_validation_diagnostics(self):
        d = Driver(TASK, [formalized(BAD), formalized(GOOD)], [{"status": "accepted", "issues": []}])
        d.step = run(event="formalized", state=d.step["state"], output=d.formalizer.pop(0))
        report = asyncio.run(constraint_validate({"problem": d.step["candidate"]}))
        d.step = run(event="validated", state=d.step["state"], validation=report)
        data = d.step["formalize_data"]
        self.assertEqual((d.step["phase"], data["attempt"], data["previous_candidate"]), ("formalize", 1, BAD))
        self.assertEqual(data["diagnostics"][0]["code"], "undefined_variable")
        result = d.play()["content"]
        self.assertEqual((result["status"], result["corrections"]), ("ready", 1))

    def test_cp04_a_consequential_omission_is_corrected(self):
        d = Driver(TASK, [formalized(GOOD), formalized(GOOD)],
                   [{"status": "correction_required", "issues": [issue("missing_constraint")]}, {"status": "accepted", "issues": []}])
        result = d.play()["content"]
        self.assertEqual((result["status"], result["corrections"], d.inferences), ("ready", 1, 4))

    def test_cp06_cp07_cp14_a_blockage_stops_with_the_most_binding_status(self):
        for kinds, status in ((["missing_information"], "insufficient_information"), (["ambiguity"], "ambiguous"),
                              (["schema_limitation"], "unsupported"), (["schema_limitation", "ambiguity", "missing_information"], "insufficient_information")):
            with self.subTest(kinds=kinds):
                d = Driver(TASK, [formalized(GOOD)], [{"status": "blocked", "issues": [issue(k) for k in kinds]}])
                result = d.play()["content"]
                self.assertEqual((result["status"], result["formalization"], len(result["issues"])), (status, None, len(kinds)))
        for status in ("insufficient_information", "ambiguous", "unsupported"):
            with self.subTest(formalizer=status):
                result = Driver(TASK, [{"status": status, "candidate_json": None, "issues": [issue()]}]).play()["content"]
                self.assertEqual((result["status"], result["formalization"], result["evaluation"]["status"]), (status, None, "not_performed"))

    def test_cp08_cp09_cp17_the_budget_ends_in_correction_limit_normally(self):
        for corrections in (0, 2, 5):
            with self.subTest(max_corrections=corrections):
                d = Driver(dict(TASK, max_corrections=corrections), [formalized(BAD)] * (corrections + 1))
                result = d.play(cap=20)["content"]
                self.assertEqual((result["status"], result["formalization"], result["corrections"], d.inferences),
                                 ("correction_limit", None, corrections, corrections + 1))
                self.assertEqual(result["issues"][0]["code"], "undefined_variable")
        d = Driver(dict(TASK, max_corrections=5), [formalized(GOOD)] * 6,
                   [{"status": "correction_required", "issues": [issue("incorrect_objective")]}] * 6)
        result = d.play(cap=19)["content"]                                       # 6 attempts x 3 phases + the last answer, under the cap of 20
        self.assertEqual((result["status"], d.inferences), ("correction_limit", 12))

    def test_cp16_a_stale_evaluation_never_makes_a_revised_invalid_candidate_ready(self):
        d = Driver(TASK, [formalized(GOOD), formalized(BAD), formalized(BAD), formalized(BAD)],
                   [{"status": "correction_required", "issues": [issue("missing_constraint")]}])
        result = d.play()["content"]
        self.assertEqual((result["status"], result["formalization"], result["evaluation"]["status"]), ("correction_limit", None, "not_performed"))

    def test_malformed_candidate_text_is_a_correctable_diagnostic(self):
        d = Driver(dict(TASK, max_corrections=1), [{"status": "formalized", "candidate_json": "{not json", "issues": []}, formalized(GOOD)],
                   [{"status": "accepted", "issues": []}])
        d.step = run(event="formalized", state=d.step["state"], output=d.formalizer.pop(0))
        self.assertEqual((d.step["phase"], d.step["formalize_data"]["diagnostics"][0]["code"]), ("formalize", "invalid_candidate_json"))
        self.assertEqual(d.play()["content"]["status"], "ready")

    def test_cp12_a_faithful_impossible_problem_can_be_ready(self):
        impossible = json.loads(json.dumps(GOOD))
        impossible["constraints"][1]["expression"]["arguments"][1] = 70
        result = Driver(TASK, [formalized(impossible)], [{"status": "accepted", "issues": []}]).play()["content"]
        self.assertEqual((result["status"], result["formalization"]), ("ready", impossible))

    def test_explicit_null_objectives_and_property_are_removed(self):
        feasible = {k: v for k, v in GOOD.items() if k != "objectives"}
        d = Driver(dict(TASK, evaluation=False), [formalized(dict(feasible, objectives=None, property=None))])
        self.assertEqual(d.play()["content"]["formalization"], feasible)

    def test_cp19_structured_knowledge_is_kept_as_given(self):
        knowledge = {"inventory": [{"part": "bolt", "count": 3}], "note": "units are pieces"}
        d = Driver(dict(TASK, knowledge=knowledge), [formalized(GOOD)])
        self.assertEqual(d.step["formalize_data"]["knowledge"], knowledge)

    def test_the_task_may_arrive_as_json_text(self):
        d = Driver(json.dumps(dict(TASK, evaluation=False)), [formalized(GOOD)])
        self.assertEqual(d.play()["content"]["status"], "ready")

    def test_cp15_inconsistent_outputs_and_bad_tasks_are_refused_never_accepted(self):
        state = run(event="begin", message={"from": "continuity:p", "content": TASK})["state"]
        validating = run(event="formalized", state=state, output=formalized(GOOD))["state"]
        for bad in ({"status": "formalized", "candidate_json": None, "issues": []}, {"status": "ambiguous", "candidate_json": None, "issues": []},
                    {"status": "guessed", "issues": []}, None):
            with self.subTest(formalizer=bad):
                with self.assertRaises(CapacityCallError):
                    run(event="formalized", state=state, output=bad)
        for bad in ({"status": "accepted", "issues": [issue("missing_constraint")]}, {"status": "correction_required", "issues": []},
                    {"status": "blocked", "issues": [issue("missing_constraint")]}, {"status": "fine", "issues": []}):
            with self.subTest(evaluator=bad):
                with self.assertRaises(CapacityCallError):
                    run(event="evaluated", state=validating, output=bad)
        for task in ({"problem": "x"}, {"problem": "x", "objective": "y", "max_corrections": 6}, {"problem": "x", "objective": "y", "prompt": "z"},
                     {"problem": "x", "objective": "y", "evaluation": "yes"}, "not json"):
            with self.subTest(task=task):
                with self.assertRaises(CapacityCallError):
                    run(event="begin", message={"from": "continuity:p", "content": task})
        with self.assertRaises(CapacityCallError):
            run(event="restart", state=state)


if __name__ == "__main__":
    unittest.main()
