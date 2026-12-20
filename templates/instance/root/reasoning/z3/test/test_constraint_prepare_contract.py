from __future__ import annotations

import runpy
import unittest
from pathlib import Path

from capacity_validation import covers

PreparationScenarios = runpy.run_path(str(Path(__file__).resolve().parents[2] / "test_support" / "preparation.py"))["PreparationScenarios"]


class ConstraintPrepareContract(PreparationScenarios, unittest.IsolatedAsyncioTestCase):
    CAPACITY_REF = "/root/reasoning/z3/constraint.prepare"
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    SCHEMA = "constraint_problem"
    TASK = {"problem": "A real x must be at least 3/2 and less than 1/2.", "objective": "Verify whether x equals zero.", "knowledge": {"mandatory": True}}
    CANDIDATE = {"variables": [{"name": "x", "type": "real"}], "constraints": [
        {"id": "lower", "expression": {"operator": "greater_or_equal", "arguments": [{"variable": "x"}, {"rational": "3/2"}]}},
        {"id": "upper", "expression": {"operator": "less_than", "arguments": [{"variable": "x"}, {"rational": "1/2"}]}},
    ], "property": {"operator": "equal", "arguments": [{"variable": "x"}, 0]}}
    INVALID = {**CANDIDATE, "variables": [{"name": "y", "type": "real"}]}
    CORRECTABLE_KIND = "incorrect_constraint"

    @covers(
        {"id": "morphing:671b18ed4acc", "description": "A constraint problem in words becomes a validated formal substance ready for resolution, or the reason it is not."},
        {"id": "invariants:54bb2c721b98", "description": "The preparation never invokes constraint.solve and never tests entailment: formalization is returned as data, and the caller decides whether to solve."},
        {"id": "invariants:89cf427080a0", "description": "Every inference goes through pilot.infer (recorded and memoized in the continuity) with its own disposition Matter and the actual constraint_problem Schema; the formalizer sees the task, the attempt, the previous candidate and the diagnostics, the evaluator sees the task and the candidate, never the formalizer's reasoning."},
        {"id": "invariants:02247503ea38", "description": "Formalization, evaluation and their retries use the instance inference defaults through pilot.infer, initially fast, with the step's generation parameters."},
        {"id": "invariants:d2a4ccd98259", "description": "Every candidate is validated by constraint.validate before any judgement; a judgement only applies to the candidate it judged."},
        {"id": "invariants:b84df6213f7c", "description": "Constraints are never changed to become satisfiable; exact values, mandatory conditions and variable domains are kept; a property being verified is never assumed; no objective direction or priority is invented."},
        {"id": "invariants:a18b81e213f6", "description": "A ready result carries the candidate exactly as validated: the caller passes it unchanged to constraint.solve."},
        {"id": "invariants:1e083a5edf3d", "description": "Nothing is persisted outside the continuity's own records: no Matter holds a transient candidate."},
        {"id": "invariants:b6f17cb3387d", "description": "Neither framework nor cognitive vocabulary is given to its specialized inferences: a Capacity pilot is a deterministic workflow."},
        {"id": "success:671193884260", "description": "One message to the sender of the task, carrying a constraint_problem_preparation."},
    )
    async def test_validation_correction_evaluation_and_memoization(self):
        await self.ready_scenario()

    @covers({"id": "invariants:b84df6213f7c", "description": "Constraints are never changed to become satisfiable; exact values, mandatory conditions and variable domains are kept; a property being verified is never assumed; no objective direction or priority is invented."})
    async def test_optimization_candidate_keeps_objective_order_and_directions(self):
        candidate = {
            "variables": [{"name": "x", "type": "integer"}, {"name": "y", "type": "real"}],
            "constraints": [{"id": "bound", "expression": {"operator": "less_or_equal", "arguments": [{"variable": "y"}, {"rational": "3/2"}]}}],
            "objectives": [{"direction": "maximize", "expression": {"variable": "x"}}, {"direction": "minimize", "expression": {"variable": "y"}}],
        }
        await self.ready_without_evaluation(candidate, {"problem": "Integer x and real y, y at most 3/2.",
                                                        "objective": "Maximize x first, then minimize y.", "knowledge": {}})

    @covers({"id": "invariants:c4e5e1173fe2", "description": "Corrections are bounded by max_corrections across validation and evaluation: at most (1 + max_corrections) candidates and (1 + max_corrections) x 2 inferences with evaluation; the loop stops through constraint.prepare_step, its iteration cap of 20 is a backstop only."})
    async def test_shared_correction_budget(self):
        await self.correction_limit_scenario()

    @covers({"id": "invariants:d4bdd31b7b8a", "description": "Missing essential information, an unresolved ambiguity or an unsupported problem stops the preparation with that status; no fact or rule is invented to complete a candidate, and the task is never changed to obtain one."})
    async def test_blockages_end_preparation(self):
        await self.blockage_scenario()

    @covers({"id": "failure:7c315517dfc4", "description": "invalid: a task that does not conform to constraint_problem_task (constraint.prepare_step)."})
    async def test_invalid_task(self):
        await self.invalid_task_scenario()

    @covers({"id": "failure:f504ea251a9d", "description": "A failure of an inference or an output contract failure (an inconsistent formalizer or evaluator envelope) is a technical failure of the treatment, never presented as a cognitive result."})
    async def test_inference_and_envelope_failures(self):
        await self.technical_failure_scenario()
