# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""#structure and #typing of constraint.validate (reasoning_z3.md, sections 1.2, 1.3 and 1.5).

Deterministic, no check of satisfiability, the candidate never changed. Each diagnostic is {code, path, message}. The types are
checked here, before Z3: a Boolean is never a number, integers and reals mix only by explicit promotion, multiply is linear only.
"""
from __future__ import annotations

import re
from fractions import Fraction
from typing import Any, Dict, List, Optional, Tuple

MAX_VARIABLES, MAX_CONSTRAINTS, MAX_NODES, MAX_DEPTH = 1000, 2000, 20000, 64
MAX_DIGITS, MAX_NAME = 40, 200
TYPES = ("integer", "real", "boolean")
NUMERIC = ("integer", "real")
RATIONAL = re.compile(r"^(-?)(\d+)/(\d+)$")
ARITY = {"add": (2, None), "subtract": (2, 2), "multiply": (2, 2), "equal": (2, 2), "not_equal": (2, 2), "greater_than": (2, 2),
         "greater_or_equal": (2, 2), "less_than": (2, 2), "less_or_equal": (2, 2), "and": (2, None), "or": (2, None), "not": (1, 1),
         "implies": (2, 2), "if_then_else": (3, 3)}
COMPARISONS = ("greater_than", "greater_or_equal", "less_than", "less_or_equal")


def is_integer(value: Any) -> bool:
    return isinstance(value, int) and not isinstance(value, bool)


def rational_of(text: Any) -> Optional[Fraction]:
    """The exact value of a rational literal "<n>/<d>", or None when it is malformed (zero or negative denominator, a float)."""
    if not isinstance(text, str):
        return None
    m = RATIONAL.match(text)
    if not m or int(m.group(3)) == 0 or len(m.group(2)) > MAX_DIGITS or len(m.group(3)) > MAX_DIGITS:
        return None
    return Fraction(int(m.group(2)) * (-1 if m.group(1) else 1), int(m.group(3)))


def _escape(token: Any) -> str:
    return str(token).replace("~", "~0").replace("/", "~1")


def pointer(*tokens: Any) -> str:
    return "".join("/" + _escape(t) for t in tokens)


class Checker:
    def __init__(self) -> None:
        self.errors: List[Dict[str, str]] = []
        self.types: Dict[str, str] = {}
        self.nodes = 0

    def add(self, code: str, path: str, message: str) -> None:
        self.errors.append({"code": code, "path": path, "message": message})

    def closed(self, value: Any, required: Tuple[str, ...], optional: Tuple[str, ...], path: str, what: str) -> bool:
        if not isinstance(value, dict):
            self.add("invalid_structure", path, f"{what} must be an object.")
            return False
        ok = True
        for key in sorted(set(value) - set(required) - set(optional)):
            code = "unsupported_construct" if key in ("code", "source", "python", "smtlib", "eval") else "invalid_structure"
            self.add(code, path + pointer(key), f"Unknown field {key!r} in {what}.")
            ok = False
        for key in required:
            if key not in value:
                self.add("invalid_structure", path + pointer(key), f"Missing field {key!r} in {what}.")
                ok = False
        return ok

    def name(self, value: Any, path: str, what: str) -> bool:
        if not isinstance(value, str) or not value:
            self.add("invalid_structure", path, f"{what} must be a nonempty string.")
            return False
        if len(value) > MAX_NAME:
            self.add("resource_limit", path, f"{what} is longer than {MAX_NAME} characters.")
            return False
        return True

    # ------------------------------------------------------------ expressions
    def expression(self, value: Any, path: str, depth: int = 0) -> Optional[str]:
        """The type of a well-typed expression (integer, real, boolean), or None after a diagnostic. Also says whether it is a constant."""
        return self._typed(value, path, depth)[0]

    def _typed(self, value: Any, path: str, depth: int) -> Tuple[Optional[str], bool]:
        self.nodes += 1
        if self.nodes > MAX_NODES:
            if self.nodes == MAX_NODES + 1:
                self.add("resource_limit", path, f"The problem holds more than {MAX_NODES} expression nodes.")
            return None, False
        if depth > MAX_DEPTH:
            self.add("resource_limit", path, f"An expression is nested deeper than {MAX_DEPTH} levels.")
            return None, False
        if isinstance(value, bool):
            return "boolean", True
        if is_integer(value):
            if len(str(abs(value))) > MAX_DIGITS:
                self.add("invalid_numeric_constant", path, f"An integer constant has more than {MAX_DIGITS} digits.")
                return None, False
            return "integer", True
        if isinstance(value, float):
            self.add("invalid_numeric_constant", path, "A floating number is not exact: write it as { \"rational\": \"<n>/<d>\" }.")
            return None, False
        if not isinstance(value, dict):
            self.add("invalid_structure", path, "An expression is an integer, a boolean, a rational, a variable or an operation.")
            return None, False
        if "rational" in value:
            if not self.closed(value, ("rational",), (), path, "A rational"):
                return None, False
            if rational_of(value["rational"]) is None:
                self.add("invalid_numeric_constant", path + "/rational",
                         "A rational is \"<signed integer>/<positive integer>\", exact, with a nonzero denominator.")
                return None, False
            return "real", True
        if "variable" in value:
            if not self.closed(value, ("variable",), (), path, "A variable reference") or not self.name(value["variable"], path + "/variable", "A variable name"):
                return None, False
            declared = self.types.get(value["variable"])
            if declared is None:
                self.add("undefined_variable", path, f"Variable {value['variable']} has not been declared.")
                return None, False
            return declared, False
        if "operator" not in value:
            self.add("invalid_structure", path, "An expression is an integer, a boolean, a rational, a variable or an operation.")
            return None, False
        if not self.closed(value, ("operator", "arguments"), (), path, "An operation"):
            return None, False
        op, arguments = value["operator"], value["arguments"]
        if op not in ARITY:
            self.add("unsupported_operator", path + "/operator", f"Operator {op!r} is not supported.")
            return None, False
        if not isinstance(arguments, list):
            self.add("invalid_structure", path + "/arguments", "arguments must be a list.")
            return None, False
        low, high = ARITY[op]
        if len(arguments) < low or (high is not None and len(arguments) > high):
            expected = f"exactly {low}" if low == high else f"at least {low}"
            self.add("invalid_arity", path + "/arguments", f"Operator {op} takes {expected} arguments, not {len(arguments)}.")
            return None, False
        typed = [self._typed(a, f"{path}/arguments/{i}", depth + 1) for i, a in enumerate(arguments)]
        if any(t is None for t, _ in typed):
            return None, False
        kinds = [t for t, _ in typed]
        constant = all(c for _, c in typed)

        def mismatch(message: str) -> Tuple[None, bool]:
            self.add("type_mismatch", path, message)
            return None, False

        if op in ("add", "subtract", "multiply"):
            if any(k not in NUMERIC for k in kinds):
                return mismatch(f"Operator {op} takes numeric arguments.")
            if op == "multiply" and not any(c for _, c in typed):
                self.add("nonlinear_expression", path, "multiply needs at least one constant argument: the fragment is linear.")
                return None, False
            return ("real" if "real" in kinds else "integer"), constant
        if op in COMPARISONS:
            if any(k not in NUMERIC for k in kinds):
                return mismatch(f"Operator {op} compares numeric arguments.")
            return "boolean", constant
        if op in ("equal", "not_equal"):
            if (kinds[0] == "boolean") != (kinds[1] == "boolean"):
                return mismatch(f"Operator {op} compares two Booleans or two numbers, never a Boolean with a number.")
            return "boolean", constant
        if op in ("and", "or", "not", "implies"):
            if any(k != "boolean" for k in kinds):
                return mismatch(f"Operator {op} takes Boolean arguments.")
            return "boolean", constant
        # if_then_else
        if kinds[0] != "boolean":
            return mismatch("The condition of if_then_else is Boolean.")
        if (kinds[1] == "boolean") != (kinds[2] == "boolean"):
            return mismatch("The two branches of if_then_else are both Boolean or both numeric.")
        branch = "boolean" if kinds[1] == "boolean" else ("real" if "real" in kinds[1:] else "integer")
        return branch, constant


def mode_of(problem: Dict[str, Any]) -> str:
    if problem.get("objectives"):
        return "optimization"
    if "property" in problem and problem["property"] is not None:
        return "verification"
    return "satisfiability"


def validate(problem: Any) -> Dict[str, Any]:
    """{valid, errors} for a candidate constraint_problem value."""
    c = Checker()
    if not c.closed(problem, ("variables", "constraints"), ("objectives", "property"), "", "The problem"):
        return {"valid": False, "errors": c.errors}
    variables, constraints = problem["variables"], problem["constraints"]
    objectives = problem.get("objectives")
    for key, value in (("variables", variables), ("constraints", constraints)):
        if not isinstance(value, list):
            c.add("invalid_structure", pointer(key), f"{key} must be a list.")
    if objectives is not None and not isinstance(objectives, list):
        c.add("invalid_structure", "/objectives", "objectives must be a list.")
    if c.errors:
        return {"valid": False, "errors": c.errors}
    if len(variables) > MAX_VARIABLES or len(constraints) > MAX_CONSTRAINTS:
        c.add("resource_limit", "", f"At most {MAX_VARIABLES} variables and {MAX_CONSTRAINTS} constraints.")
        return {"valid": False, "errors": c.errors}

    for i, declaration in enumerate(variables):                        # Z01, Z02
        path = f"/variables/{i}"
        if not c.closed(declaration, ("name", "type"), (), path, "A variable declaration") or not c.name(declaration["name"], path + "/name", "A variable name"):
            continue
        if declaration["type"] not in TYPES:
            c.add("unsupported_type", path + "/type", f"Type {declaration['type']!r} is not integer, real or boolean.")
            continue
        if declaration["name"] in c.types:
            c.add("duplicate_variable", path + "/name", f"Variable {declaration['name']} is declared twice.")
            continue
        c.types[declaration["name"]] = declaration["type"]

    ids: set = set()
    for i, constraint in enumerate(constraints):                       # Z07, Z10
        path = f"/constraints/{i}"
        if not c.closed(constraint, ("id", "expression"), (), path, "A constraint") or not c.name(constraint["id"], path + "/id", "A constraint id"):
            continue
        if constraint["id"] in ids:
            c.add("duplicate_constraint_id", path + "/id", f"Constraint id {constraint['id']} is used twice.")
        ids.add(constraint["id"])
        kind = c.expression(constraint["expression"], path + "/expression")
        if kind is not None and kind != "boolean":
            c.add("non_boolean_constraint", path + "/expression", f"Constraint {constraint['id']} is {kind}, not Boolean.")

    for i, objective in enumerate(objectives or []):                   # Z08
        path = f"/objectives/{i}"
        if not c.closed(objective, ("direction", "expression"), (), path, "An objective"):
            continue
        if objective["direction"] not in ("minimize", "maximize"):
            c.add("invalid_structure", path + "/direction", "direction is minimize or maximize.")
        kind = c.expression(objective["expression"], path + "/expression")
        if kind is not None and kind not in NUMERIC:
            c.add("non_numeric_objective", path + "/expression", "An objective is numeric.")

    if "property" in problem and problem["property"] is not None:     # Z09, Z12
        kind = c.expression(problem["property"], "/property")
        if kind is not None and kind != "boolean":
            c.add("non_boolean_property", "/property", "The property is Boolean.")
        if objectives:
            c.add("conflicting_resolution_modes", "", "A problem optimizes objectives or verifies a property, never both.")
    return {"valid": not c.errors, "errors": c.errors}
