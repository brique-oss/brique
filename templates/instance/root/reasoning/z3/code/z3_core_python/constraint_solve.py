# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
from __future__ import annotations

from constraint_problem import checks, solve
from constraint_problem import params as arguments

DEFAULT_TIMEOUT_MS, MAX_TIMEOUT_MS = 5000, 60000


# <brique:capacity name="constraint.solve">
# <brique:section id="#root">
async def constraint_solve(params) -> dict:
    """A constraint_problem becomes what can be established about it (capacity/constraint.solve.json)."""
    from wrapper.errors import CapacityCallError
    problem = await arguments.value(params, "problem")
    if problem is None:
        raise CapacityCallError("invalid", "problem is required: a constraint_problem value", {"reason": "invalid_params"})
    try:
        timeout_ms = arguments.bounded(await arguments.value(params, "timeout_ms"), "timeout_ms", DEFAULT_TIMEOUT_MS, MAX_TIMEOUT_MS)
    except ValueError as exc:
        raise CapacityCallError("invalid", str(exc), {"reason": "invalid_params"}) from exc

    # --- #validate: independently, even after a preparation ---------------------------------------------------------
    # <brique:section id="#validate">
    report = checks.check(problem)
    if not report["valid"]:
        return solve.result(None, "invalid_problem", errors=report["errors"])

    # --- #compile, the mode, #serialize --------------------------------------------------------------------------------
    return await solve.resolve(problem, timeout_ms)
# </brique:capacity>
