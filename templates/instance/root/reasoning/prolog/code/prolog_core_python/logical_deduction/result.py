# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""#classify of logic.solve: the answers of the engine as a logical_deduction_result, the constants back to their exact type."""
from __future__ import annotations

from typing import Any, Dict, List, Optional


def constant(value: List[Any]) -> Any:
    tag, payload = value
    return int(payload) if tag == "i" else str(payload)


def _result(status: str, entailed: Optional[bool], solutions: List[Dict[str, Any]], complete: bool, termination: Optional[str],
            errors: List[Dict[str, Any]]) -> Dict[str, Any]:
    return {"status": status, "entailed": entailed, "solutions": solutions, "complete": complete, "termination": termination, "errors": errors}


def invalid(errors: List[Dict[str, Any]]) -> Dict[str, Any]:
    return _result("invalid_problem", None, [], False, None, errors)


def classify(stopped: str, tuples: List[List[Any]], returned: List[str], limit: int) -> Dict[str, Any]:
    cut = "timeout" if stopped == "timeout" else "resource_limit"
    if not returned:                                                  # existential: one witness answers the question
        if tuples:
            return _result("completed", True, [{}], True, "exhausted", [])
        if stopped == "done":
            return _result("completed", False, [], True, "exhausted", [])
        return _result("partial", None, [], False, cut, [])
    solutions = [{name: constant(v) for name, v in zip(returned, values)} for values in tuples[:limit]]
    if stopped == "done" and len(tuples) <= limit:
        return _result("completed", bool(solutions), solutions, True, "exhausted", [])
    termination = "solution_limit" if stopped == "done" else cut      # one tuple more than the limit: some were left out
    return _result("partial", True if solutions else None, solutions, False, termination, [])
