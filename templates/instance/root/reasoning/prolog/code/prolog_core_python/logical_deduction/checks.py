# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""The validation of logic.validate, which logic.solve applies again (#structure, #invariants, #construct)."""
from __future__ import annotations

from typing import Any, Dict

from . import compile as compiler
from . import prolog
from .validate import validate


async def check(problem: Any) -> Dict[str, Any]:
    """{valid, errors}: shape, formal invariants and compilability, without executing the query."""
    # <brique:section id="#structure">
    # <brique:section id="#invariants">
    report = validate(problem)                                       # #structure, #invariants
    if not report["valid"]:
        return report
    # <brique:section id="#construct">
    failure = await prolog.construct(*compiler.compile_problem(problem)[:3])          # #construct
    if failure is not None:
        return {"valid": False, "errors": [{"code": "compilation_failed", "path": "", "message": f"Compilation failed: {failure}"}]}
    return report
