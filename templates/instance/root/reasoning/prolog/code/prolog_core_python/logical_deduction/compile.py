# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""A validated logical_deduction value as the data of the engine (engine.pl): never Prolog source.

A constant becomes [s, Text] or [i, Integer] (typed, injective), a variable [v, Name], an atom [Relation, Arguments]. The inverse
mapping of the answers is in serialize.py.
"""
from __future__ import annotations

from typing import Any, Dict, List, Tuple

from .validate import is_integer


def argument(value: Any) -> List[Any]:
    if isinstance(value, dict):
        return ["v", value["variable"]]
    if is_integer(value):
        return ["i", value]
    return ["s", value]


def atom(value: Dict[str, Any]) -> List[Any]:
    return [value["relation"], [argument(a) for a in value["arguments"]]]


def compile_problem(problem: Dict[str, Any]) -> Tuple[List[Any], List[Any], List[Any], List[str]]:
    """(facts, rules, query conditions, returned variable names) in the form the engine reads."""
    facts = [atom(f) for f in problem["facts"]]
    rules = [[atom(r["conclusion"]), [atom(c) for c in r["conditions"]]] for r in problem["rules"]]
    conditions = [atom(c) for c in problem["query"]["conditions"]]
    return facts, rules, conditions, list(problem["query"]["return"])
