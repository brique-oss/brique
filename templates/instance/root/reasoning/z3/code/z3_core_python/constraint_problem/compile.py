# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""#compile: a validated constraint_problem as Z3Py objects in a fresh context (reasoning_z3.md, section 2.2).

Never generated Python or SMT-LIB: the expression tree is built node by node. Symbols get internal names (v0, v1, ...) mapped back to
the original names; constants are exact (IntVal, RealVal from a fraction, BoolVal); an integer meets a real only through ToReal.
"""
from __future__ import annotations

from typing import Any, Dict, List

import z3

from .validate import NUMERIC, mode_of, rational_of


class Compiled:
    """The Z3 terms of one call, in its own context."""

    def __init__(self, problem: Dict[str, Any]) -> None:
        self.ctx = z3.Context()
        self.types: Dict[str, str] = {}
        self.symbols: Dict[str, Any] = {}
        self.names: Dict[str, str] = {}                   # internal symbol -> original name
        for i, declaration in enumerate(problem["variables"]):
            internal = f"v{i}"
            maker = {"integer": z3.Int, "real": z3.Real, "boolean": z3.Bool}[declaration["type"]]
            self.symbols[declaration["name"]] = maker(internal, self.ctx)
            self.types[declaration["name"]] = declaration["type"]
            self.names[internal] = declaration["name"]
        self.constraints = [(c["id"], self.term(c["expression"])[0]) for c in problem["constraints"]]
        self.objectives = [(o["direction"], self.numeric(o["expression"])) for o in (problem.get("objectives") or [])]
        has_property = problem.get("property") is not None
        self.property = self.term(problem["property"])[0] if has_property else None
        self.mode = mode_of(problem)

    # ------------------------------------------------------------ terms
    def numeric(self, value: Any):
        term, kind = self.term(value)
        return term

    def _promote(self, terms: List[Any], kinds: List[str]):
        if "real" in kinds:
            return [z3.ToReal(t) if k == "integer" else t for t, k in zip(terms, kinds)], "real"
        return terms, "integer"

    def term(self, value: Any):
        """(Z3 term, type) of a validated expression."""
        ctx = self.ctx
        if isinstance(value, bool):
            return z3.BoolVal(value, ctx), "boolean"
        if isinstance(value, int):
            return z3.IntVal(value, ctx), "integer"
        if "rational" in value:
            fraction = rational_of(value["rational"])
            return z3.RealVal(f"{fraction.numerator}/{fraction.denominator}", ctx), "real"
        if "variable" in value:
            name = value["variable"]
            return self.symbols[name], self.types[name]
        op = value["operator"]
        pairs = [self.term(a) for a in value["arguments"]]
        terms, kinds = [p[0] for p in pairs], [p[1] for p in pairs]
        if op in ("add", "subtract", "multiply"):
            terms, kind = self._promote(terms, kinds)
            if op == "add":
                return z3.Sum(terms), kind
            return (terms[0] - terms[1] if op == "subtract" else terms[0] * terms[1]), kind
        if op in ("greater_than", "greater_or_equal", "less_than", "less_or_equal", "equal", "not_equal"):
            if kinds[0] in NUMERIC:
                terms, _ = self._promote(terms, kinds)
            a, b = terms
            build = {"greater_than": lambda: a > b, "greater_or_equal": lambda: a >= b, "less_than": lambda: a < b,
                     "less_or_equal": lambda: a <= b, "equal": lambda: a == b, "not_equal": lambda: a != b}[op]
            return build(), "boolean"                                     # only the operation asked: > has no meaning on Booleans
        if op == "and":
            return z3.And(terms), "boolean"
        if op == "or":
            return z3.Or(terms), "boolean"
        if op == "not":
            return z3.Not(terms[0]), "boolean"
        if op == "implies":
            return z3.Implies(terms[0], terms[1]), "boolean"
        # if_then_else
        branches, branch_kinds = terms[1:], kinds[1:]
        if branch_kinds[0] in NUMERIC:
            branches, kind = self._promote(branches, branch_kinds)
        else:
            kind = "boolean"
        return z3.If(terms[0], branches[0], branches[1]), kind


def compile_problem(problem: Dict[str, Any]) -> Compiled:
    return Compiled(problem)
