# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
from __future__ import annotations

from logical_deduction import checks, prolog, result
from logical_deduction import compile as compiler
from logical_deduction import params as arguments

DEFAULT_SOLUTIONS, MAX_SOLUTIONS = 100, 10000
DEFAULT_TIMEOUT_MS, MAX_TIMEOUT_MS = 5000, 60000


# <brique:capacity name="logic.solve">
# <brique:section id="#root">
async def logic_solve(params) -> dict:
    """A logical_deduction problem becomes what its knowledge entails for its query (capacity/logic.solve.json)."""
    from wrapper.errors import CapacityCallError
    problem = await arguments.value(params, "problem")
    if problem is None:
        raise CapacityCallError("invalid", "problem is required: a logical_deduction value", {"reason": "invalid_params"})
    try:
        limit = arguments.bounded(await arguments.value(params, "max_solutions"), "max_solutions", DEFAULT_SOLUTIONS, MAX_SOLUTIONS)
        timeout_ms = arguments.bounded(await arguments.value(params, "timeout_ms"), "timeout_ms", DEFAULT_TIMEOUT_MS, MAX_TIMEOUT_MS)
    except ValueError as exc:
        raise CapacityCallError("invalid", str(exc), {"reason": "invalid_params"}) from exc

    # --- #validate: independently, even after a preparation ---------------------------------------------------------
    # <brique:section id="#validate">
    report = await checks.check(problem)
    if not report["valid"]:
        return result.invalid(report["errors"])

    # --- #load, #search, #release -------------------------------------------------------------------------------------
    facts, rules, conditions, returned = compiler.compile_problem(problem)
    stopped, tuples = await prolog.search(facts, rules, conditions, returned, limit, timeout_ms / 1000.0)

    # --- #classify ----------------------------------------------------------------------------------------------------
    # <brique:section id="#classify">
    return result.classify(stopped, tuples, returned, limit)
# </brique:capacity>
