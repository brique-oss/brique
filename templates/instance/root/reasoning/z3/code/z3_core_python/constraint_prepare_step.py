# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
from __future__ import annotations

from constraint_problem import params as arguments
from constraint_problem import preparation


# <brique:capacity name="constraint.prepare_step">
# <brique:section id="#root">
async def constraint_prepare_step(params) -> dict:
    """One event of the preparation of constraint.prepare becomes its next step (capacity/constraint.prepare_step.json)."""
    from wrapper.errors import CapacityCallError
    try:
        return preparation.advance(await arguments.value(params, "event"),
                                   message=await arguments.value(params, "message"),
                                   state=await arguments.value(params, "state"),
                                   output=await arguments.value(params, "output"),
                                   validation=await arguments.value(params, "validation"))
    except preparation.Refusal as exc:
        raise CapacityCallError("invalid", str(exc), {"reason": "invalid_params"}) from exc
# </brique:capacity>
