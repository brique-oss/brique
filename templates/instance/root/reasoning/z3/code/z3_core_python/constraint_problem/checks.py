# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""The validation of constraint.validate, which constraint.solve applies again (#structure, #typing, #compile)."""
from __future__ import annotations

from typing import Any, Dict

from .solve import compiles
from .validate import validate


def check(problem: Any) -> Dict[str, Any]:
    # <brique:section id="#structure">
    # <brique:section id="#typing">
    report = validate(problem)                                       # #structure, #typing
    if not report["valid"]:
        return report
    # <brique:section id="#compile">
    failure = compiles(problem)                                      # #compile: no check
    if failure is not None:
        return {"valid": False, "errors": [{"code": "compilation_failed", "path": "", "message": f"Compilation failed: {failure}"}]}
    return report
