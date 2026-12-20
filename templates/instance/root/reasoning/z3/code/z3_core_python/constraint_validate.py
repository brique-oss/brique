# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
from __future__ import annotations

from constraint_problem import checks, params as arguments


# <brique:capacity name="constraint.validate">
# <brique:section id="#root">
async def constraint_validate(params) -> dict:
    """A candidate constraint_problem value becomes a validation report, without resolving it (capacity/constraint.validate.json)."""
    from wrapper.errors import CapacityCallError
    problem = await arguments.value(params, "problem")
    if problem is None:
        raise CapacityCallError("invalid", "problem is required: a constraint_problem value", {"reason": "invalid_params"})
    return checks.check(problem)
# </brique:capacity>
