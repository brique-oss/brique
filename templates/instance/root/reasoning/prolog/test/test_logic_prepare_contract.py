from __future__ import annotations

import runpy
import unittest
from pathlib import Path

from capacity_validation import covers

PreparationScenarios = runpy.run_path(str(Path(__file__).resolve().parents[2] / "test_support" / "preparation.py"))["PreparationScenarios"]


class LogicPrepareContract(PreparationScenarios, unittest.IsolatedAsyncioTestCase):
    CAPACITY_REF = "/root/reasoning/prolog/logic.prepare"
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    SCHEMA = "logical_deduction"
    TASK = {"problem": "The only edge is from A to B.", "objective": "Does an edge from A to C follow?", "knowledge": {"closed_facts": True}}
    CANDIDATE = {"facts": [{"relation": "edge", "arguments": ["A", "B"]}], "rules": [],
                 "query": {"conditions": [{"relation": "edge", "arguments": ["A", "C"]}], "return": []}}
    INVALID = {**CANDIDATE, "query": {"conditions": [{"relation": "missing", "arguments": ["A", "C"]}], "return": []}}
    CORRECTABLE_KIND = "incorrect_query"

    @covers(
        {"id": "morphing:4f878805c6b1", "description": "A deductive problem in words becomes a validated formal substance ready for resolution, or the reason it is not."},
        {"id": "invariants:e1d2a1e63db8", "description": "The preparation never invokes logic.solve and never tests entailment: formalization is returned as data, and the caller decides whether to solve."},
        {"id": "invariants:79524ac3de45", "description": "Every inference goes through pilot.infer (recorded and memoized in the continuity) with its own disposition Matter and the actual logical_deduction Schema; the formalizer sees the task, the attempt, the previous candidate and the diagnostics, the evaluator sees the task and the candidate, never the formalizer's reasoning."},
        {"id": "invariants:02247503ea38", "description": "Formalization, evaluation and their retries use the instance inference defaults through pilot.infer, initially fast, with the step's generation parameters."},
        {"id": "invariants:e60ef4d7a010", "description": "Every candidate is validated by logic.validate before any judgement; a judgement only applies to the candidate it judged."},
        {"id": "invariants:d64f657a43c5", "description": "A ready result carries the candidate exactly as validated: the caller passes it unchanged to logic.solve."},
        {"id": "invariants:1e083a5edf3d", "description": "Nothing is persisted outside the continuity's own records: no Matter holds a transient candidate."},
        {"id": "invariants:b6f17cb3387d", "description": "Neither framework nor cognitive vocabulary is given to its specialized inferences: a Capacity pilot is a deterministic workflow."},
        {"id": "success:39e13022fa30", "description": "One message to the sender of the task, carrying a logical_deduction_preparation."},
    )
    async def test_validation_correction_evaluation_and_memoization(self):
        await self.ready_scenario()

    @covers({"id": "invariants:d64f657a43c5", "description": "A ready result carries the candidate exactly as validated: the caller passes it unchanged to logic.solve."})
    async def test_valid_candidate_without_evaluation_is_ready(self):
        await self.ready_without_evaluation(self.CANDIDATE, self.TASK)

    @covers({"id": "invariants:3f659b11a756", "description": "Corrections are bounded by max_corrections across validation and evaluation: at most (1 + max_corrections) candidates and (1 + max_corrections) x 2 inferences with evaluation; the loop stops through logic.prepare_step, its iteration cap of 20 is a backstop only."})
    async def test_shared_correction_budget(self):
        await self.correction_limit_scenario()

    @covers({"id": "invariants:d4bdd31b7b8a", "description": "Missing essential information, an unresolved ambiguity or an unsupported problem stops the preparation with that status; no fact or rule is invented to complete a candidate, and the task is never changed to obtain one."})
    async def test_blockages_end_preparation(self):
        await self.blockage_scenario()

    @covers({"id": "failure:26df3ff69b69", "description": "invalid: a task that does not conform to logical_deduction_task (logic.prepare_step)."})
    async def test_invalid_task(self):
        await self.invalid_task_scenario()

    @covers({"id": "failure:f504ea251a9d", "description": "A failure of an inference or an output contract failure (an inconsistent formalizer or evaluator envelope) is a technical failure of the treatment, never presented as a cognitive result."})
    async def test_inference_and_envelope_failures(self):
        await self.technical_failure_scenario()
