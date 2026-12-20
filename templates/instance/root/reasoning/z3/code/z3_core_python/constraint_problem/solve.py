# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""#feasibility, #verification, #optimization and #serialize of constraint.solve (reasoning_z3.md, sections 2.3 to 2.7).

One call, one fresh Z3 context, one deadline shared by compilation and every check (each check gets what remains). An interrupted or
inconclusive check is unknown, never a logical answer. Values are exact: integers, Booleans, reals as reduced rationals.
"""
from __future__ import annotations

import asyncio
import concurrent.futures
import time
from fractions import Fraction
from typing import Any, Dict, List, Optional

import z3

from .compile import Compiled, compile_problem

_THREADS = concurrent.futures.ThreadPoolExecutor(max_workers=4, thread_name_prefix="z3")   # each call has its own context: no sharing


class Deadline:
    def __init__(self, timeout_ms: int) -> None:
        self.end = time.monotonic() + timeout_ms / 1000.0

    def remaining_ms(self) -> int:
        return int((self.end - time.monotonic()) * 1000)


# ---------------------------------------------------------------- exact values
def exact(value: Any, kind: str) -> Any:
    """A Z3 numeral or Boolean as an exact JSON value of the given type."""
    if kind == "boolean":
        return z3.is_true(value)
    if z3.is_int_value(value):
        return value.as_long() if kind == "integer" else {"rational": f"{value.as_long()}/1"}
    if z3.is_rational_value(value):
        fraction = Fraction(value.numerator_as_long(), value.denominator_as_long())
        if kind == "integer" and fraction.denominator == 1:
            return fraction.numerator
        return {"rational": f"{fraction.numerator}/{fraction.denominator}"}
    raise ValueError(f"a value that is not an exact numeral: {value}")


def _kind(term) -> str:
    if z3.is_bool(term):
        return "boolean"
    return "integer" if z3.is_int(term) else "real"


def model_of(c: Compiled, model) -> Dict[str, Any]:
    """Every declared variable, keyed by its original name: one possible witness (an unconstrained value is arbitrary)."""
    return {name: exact(model.eval(symbol, model_completion=True), c.types[name]) for name, symbol in c.symbols.items()}


def values_of(c: Compiled, model) -> List[Any]:
    return [exact(model.eval(term, model_completion=True), _kind(term)) for _, term in c.objectives]


def bound(values, kind: str) -> Any:
    """[infinite, finite, epsilon] coefficients of an objective bound as an exact value, an infinity, or a finite part with an infinitesimal."""
    infinite, finite, epsilon = values[0], values[1], values[2]
    inf = exact(z3.simplify(infinite), "real")
    if inf != {"rational": "0/1"}:
        return {"infinity": "positive" if Fraction(inf["rational"]) > 0 else "negative"}
    eps = exact(z3.simplify(epsilon), "real")
    value = exact(z3.simplify(finite), kind)
    if eps != {"rational": "0/1"}:
        return {"finite": exact(z3.simplify(finite), "real"), "epsilon": eps}
    return value


# <brique:section id="#serialize">
def result(mode: Optional[str], status: str, *, model=None, values=None, bounds=None, core=None, reason=None, errors=None) -> Dict[str, Any]:
    return {"mode": mode, "status": status, "model": model, "objective_values": values or [], "objective_bounds": bounds or [],
            "unsat_core": core or [], "reason": reason, "errors": errors or []}


# ---------------------------------------------------------------- checks
def _solver(c: Compiled, deadline: Deadline, extra=(), tracked: bool = False):
    solver = z3.Solver(ctx=c.ctx)
    solver.set("timeout", max(1, deadline.remaining_ms()))
    labels: Dict[str, str] = {}
    for i, (cid, term) in enumerate(c.constraints):
        if tracked:
            label = f"c{i}"
            labels[label] = cid
            solver.assert_and_track(term, z3.Bool(label, c.ctx))
        else:
            solver.add(term)
    for term in extra:
        solver.add(term)
    return solver, labels


def _core(solver, labels: Dict[str, str]) -> List[str]:
    try:
        return [labels[str(label)] for label in solver.unsat_core() if str(label) in labels]
    except z3.Z3Exception:
        return []


def _unknown(mode: str, reason: str) -> Dict[str, Any]:
    return result(mode, "unknown", reason=reason)


# <brique:section id="#feasibility">
def feasibility(c: Compiled, deadline: Deadline) -> Dict[str, Any]:
    solver, labels = _solver(c, deadline, tracked=True)
    outcome = solver.check()
    if outcome == z3.sat:
        return result("satisfiability", "sat", model=model_of(c, solver.model()))
    if outcome == z3.unsat:
        return result("satisfiability", "unsat", core=_core(solver, labels))
    return _unknown("satisfiability", solver.reason_unknown())


# <brique:section id="#verification">
def verification(c: Compiled, deadline: Deadline) -> Dict[str, Any]:
    solver, labels = _solver(c, deadline, tracked=True)                 # the constraints alone first: never verified on inconsistent ones
    outcome = solver.check()
    if outcome == z3.unsat:
        return result("verification", "inconsistent_assumptions", core=_core(solver, labels))
    if outcome != z3.sat:
        return _unknown("verification", solver.reason_unknown())
    if deadline.remaining_ms() <= 0:
        return _unknown("verification", "the deadline was reached")
    negated, _ = _solver(c, deadline, extra=[z3.Not(c.property)])        # the property is never an assumption
    outcome = negated.check()
    if outcome == z3.unsat:
        return result("verification", "verified")
    if outcome == z3.sat:
        return result("verification", "counterexample", model=model_of(c, negated.model()))
    return _unknown("verification", negated.reason_unknown())


# <brique:section id="#optimization">
def optimization(c: Compiled, deadline: Deadline) -> Dict[str, Any]:
    """Lexicographic: each objective under the attained values of the earlier ones; never past an unbounded or unattained one."""
    fixed: List[Any] = []
    bounds: List[Any] = [{"lower": None, "upper": None} for _ in c.objectives]
    witness = None
    for i, (direction, term) in enumerate(c.objectives):
        if deadline.remaining_ms() <= 0:
            return _unknown("optimization", "the deadline was reached")
        opt = z3.Optimize(ctx=c.ctx)
        opt.set("timeout", max(1, deadline.remaining_ms()))
        for _, constraint in c.constraints:
            opt.add(constraint)
        for f in fixed:
            opt.add(f)
        handle = opt.maximize(term) if direction == "maximize" else opt.minimize(term)
        outcome = opt.check()
        if outcome == z3.unsat:                                          # only the first can be: the later ones add attained values
            solver, labels = _solver(c, deadline, tracked=True)
            core = _core(solver, labels) if deadline.remaining_ms() > 0 and solver.check() == z3.unsat else []
            return result("optimization", "unsat", core=core)
        if outcome != z3.sat:
            return _unknown("optimization", opt.reason_unknown())
        kind = _kind(term)
        lower, upper = bound(handle.lower_values(), kind), bound(handle.upper_values(), kind)
        bounds[i] = {"lower": lower, "upper": upper}
        target = upper if direction == "maximize" else lower
        witness = opt.model()
        if isinstance(target, dict) and "infinity" in target:
            return result("optimization", "unbounded", model=model_of(c, witness), values=values_of(c, witness), bounds=bounds,
                          reason=f"objective {i} is unbounded: no lower-priority objective was optimized")
        if isinstance(target, dict) and "epsilon" in target:
            return result("optimization", "bound_not_attained", model=model_of(c, witness), values=values_of(c, witness), bounds=bounds,
                          reason=f"objective {i} approaches its bound without attaining it")
        optimum = (z3.IntVal(target, c.ctx) if kind == "integer"
                   else z3.RealVal(target["rational"] if isinstance(target, dict) else str(target), c.ctx))
        if deadline.remaining_ms() <= 0:
            return _unknown("optimization", "the deadline was reached")
        confirm, _ = _solver(c, deadline, extra=fixed + [term == optimum])  # the optimum is reported only when a model attains it exactly
        outcome = confirm.check()
        if outcome == z3.unsat:
            return result("optimization", "bound_not_attained", model=model_of(c, witness), values=values_of(c, witness), bounds=bounds,
                          reason=f"no model attains the bound of objective {i}")
        if outcome != z3.sat:
            return _unknown("optimization", confirm.reason_unknown())
        witness = confirm.model()
        fixed.append(term == optimum)
    return result("optimization", "optimal", model=model_of(c, witness), values=values_of(c, witness), bounds=bounds)


def _resolve(problem: Dict[str, Any], timeout_ms: int) -> Dict[str, Any]:
    deadline = Deadline(timeout_ms)
    # <brique:section id="#compile">
    compiled = compile_problem(problem)                                  # #compile, inside the deadline
    mode = compiled.mode
    if deadline.remaining_ms() <= 0:
        return _unknown(mode, "the deadline was reached during compilation")
    try:
        if mode == "satisfiability":
            return feasibility(compiled, deadline)
        if mode == "verification":
            return verification(compiled, deadline)
        return optimization(compiled, deadline)
    except z3.Z3Exception as exc:                                        # a limit of Z3 itself (memory, cancellation)
        return _unknown(mode, f"Z3 could not complete: {exc}")


async def resolve(problem: Dict[str, Any], timeout_ms: int) -> Dict[str, Any]:
    return await asyncio.get_running_loop().run_in_executor(_THREADS, _resolve, problem, timeout_ms)


def compiles(problem: Dict[str, Any]) -> Optional[str]:
    """#compile of constraint.validate: the terms built, no check run. The failure message, else None."""
    try:
        compile_problem(problem)
    except Exception as exc:                                             # noqa: BLE001
        return str(exc)[:300]
    return None
