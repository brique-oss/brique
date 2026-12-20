# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
from __future__ import annotations

from logical_deduction import checks, params as arguments


# <brique:capacity name="logic.validate">
# <brique:section id="#root">
async def logic_validate(params) -> dict:
    """A candidate logical_deduction value becomes a validation report, without resolving it (capacity/logic.validate.json)."""
    from wrapper.errors import CapacityCallError
    problem = await arguments.value(params, "problem")
    if problem is None:
        raise CapacityCallError("invalid", "problem is required: a logical_deduction value", {"reason": "invalid_params"})
    return await checks.check(problem)
# </brique:capacity>
