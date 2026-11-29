# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""Deterministic validation of a logical_deduction candidate (reasoning_prolog.md, sections 1.2 and 1.4).

Structural and formal only: no query is run, nothing is entailed or refuted here. The candidate is never changed. Each diagnostic is
{code, path, message}: a stable code, a JSON Pointer into the candidate, a readable sentence.
"""
from __future__ import annotations

from typing import Any, Dict, List, Optional, Tuple

# Bounds of one problem: an input beyond them is refused before any compilation (a limit, never a silent truncation).
MAX_ITEMS = 20000            # facts + rules + query atoms
MAX_ARITY = 32
MAX_CONDITIONS = 64          # atoms in one rule or in the query
MAX_TEXT = 1000              # characters of a constant, a relation or a variable name
MAX_INTEGER_DIGITS = 18      # an integer constant within +/- 10^18


def _escape(token: Any) -> str:
    return str(token).replace("~", "~0").replace("/", "~1")


def pointer(*tokens: Any) -> str:
    return "".join("/" + _escape(t) for t in tokens)


class Diagnostics:
    def __init__(self) -> None:
        self.errors: List[Dict[str, str]] = []

    def add(self, code: str, path: str, message: str) -> None:
        self.errors.append({"code": code, "path": path, "message": message})


def is_integer(value: Any) -> bool:
    return isinstance(value, int) and not isinstance(value, bool)


def _closed(value: Any, keys: Tuple[str, ...], path: str, what: str, d: Diagnostics) -> bool:
    """value is an object with exactly these keys; unknown fields are refused."""
    if not isinstance(value, dict):
        d.add("invalid_structure", path, f"{what} must be an object with {', '.join(keys)}.")
        return False
    unknown = sorted(set(value) - set(keys))
    missing = [k for k in keys if k not in value]
    for k in unknown:
        d.add("invalid_structure", path + pointer(k), f"Unknown field {k!r} in {what}.")
    for k in missing:
        d.add("invalid_structure", path + pointer(k), f"Missing field {k!r} in {what}.")
    return not unknown and not missing


def _name(value: Any, path: str, what: str, d: Diagnostics) -> bool:
    if not isinstance(value, str) or not value:
        d.add("invalid_structure", path, f"{what} must be a nonempty string.")
        return False
    if len(value) > MAX_TEXT:
        d.add("resource_limit", path, f"{what} is longer than {MAX_TEXT} characters.")
        return False
    return True


def _constant_ok(value: Any, path: str, d: Diagnostics) -> bool:
    if isinstance(value, str):
        if len(value) > MAX_TEXT:
            d.add("resource_limit", path, f"A string constant is longer than {MAX_TEXT} characters.")
            return False
        return True
    if is_integer(value):
        if len(str(abs(value))) > MAX_INTEGER_DIGITS:
            d.add("resource_limit", path, f"An integer constant has more than {MAX_INTEGER_DIGITS} digits.")
            return False
        return True
    return False


def _is_variable(value: Any) -> bool:
    return isinstance(value, dict) and set(value) == {"variable"}


class Checker:
    def __init__(self) -> None:
        self.d = Diagnostics()
        self.arity: Dict[str, Tuple[int, str]] = {}          # relation -> (arity, path of its first use)
        self.defined: set = set()                             # relations with a fact or a rule conclusion
        self.used: List[Tuple[str, str]] = []                # (relation, path) used in conditions

    def relation(self, atom: Dict[str, Any], path: str, n: int) -> None:
        name = atom["relation"]
        if n < 1:
            self.d.add("invalid_arity", path + "/arguments", f"Relation {name} has no argument: an arity of at least 1 is required.")
            return
        if n > MAX_ARITY:
            self.d.add("resource_limit", path + "/arguments", f"Relation {name} has more than {MAX_ARITY} arguments.")
            return
        known = self.arity.get(name)
        if known is None:
            self.arity[name] = (n, path)
        elif known[0] != n:
            self.d.add("inconsistent_arity", path + "/arguments",
                       f"Relation {name} is used with {n} arguments here and {known[0]} at {known[1]}.")

    def argument(self, value: Any, path: str, variables_allowed: bool, scope: Optional[set]) -> None:
        if _is_variable(value):
            if not variables_allowed:
                self.d.add("variable_in_fact", path, "A fact contains only constants, not variables.")
                return
            if _name(value["variable"], path + "/variable", "A variable name", self.d) and scope is not None:
                scope.add(value["variable"])
            return
        if isinstance(value, dict) and "variable" in value:
            self.d.add("invalid_argument", path, "A variable is exactly {\"variable\": <name>}.")
            return
        if isinstance(value, (dict, list)) or isinstance(value, bool) or isinstance(value, float) or value is None:
            if isinstance(value, dict) and ("source" in value or "code" in value or "prolog" in value):
                self.d.add("unsupported_construct", path, "Source code or executable constructions are not accepted.")
            else:
                self.d.add("invalid_argument", path, "An argument is a string, an integer or {\"variable\": <name>}.")
            return
        _constant_ok(value, path, self.d)

    def atom(self, atom: Any, path: str, *, variables_allowed: bool, scope: Optional[set], use: bool) -> None:
        if not _closed(atom, ("relation", "arguments"), path, "An atom", self.d):
            return
        if not _name(atom["relation"], path + "/relation", "A relation", self.d):
            return
        arguments = atom["arguments"]
        if not isinstance(arguments, list):
            self.d.add("invalid_structure", path + "/arguments", "arguments must be a list.")
            return
        self.relation(atom, path, len(arguments))
        for i, value in enumerate(arguments):
            self.argument(value, f"{path}/arguments/{i}", variables_allowed, scope)
        if use:
            self.used.append((atom["relation"], path + "/relation"))


def validate(problem: Any) -> Dict[str, Any]:
    """{valid, errors} for a candidate logical_deduction value."""
    c = Checker()
    d = c.d
    if not _closed(problem, ("facts", "rules", "query"), "", "The problem", d):
        return {"valid": False, "errors": d.errors}
    facts, rules, query = problem["facts"], problem["rules"], problem["query"]
    for key, value in (("facts", facts), ("rules", rules)):
        if not isinstance(value, list):
            d.add("invalid_structure", pointer(key), f"{key} must be a list.")
    if d.errors:
        return {"valid": False, "errors": d.errors}
    size = len(facts) + sum(1 + len(r.get("conditions") or []) for r in rules if isinstance(r, dict))
    if isinstance(query, dict) and isinstance(query.get("conditions"), list):
        size += len(query["conditions"])
    if size > MAX_ITEMS:
        d.add("resource_limit", "", f"The problem holds more than {MAX_ITEMS} atoms.")
        return {"valid": False, "errors": d.errors}

    for i, fact in enumerate(facts):                                   # L01, L02, L03
        path = f"/facts/{i}"
        c.atom(fact, path, variables_allowed=False, scope=None, use=False)
        if isinstance(fact, dict) and isinstance(fact.get("relation"), str):
            c.defined.add(fact["relation"])

    for i, rule in enumerate(rules):                                   # L02, L03, L04, L06, L08
        path = f"/rules/{i}"
        if not _closed(rule, ("conclusion", "conditions"), path, "A rule", d):
            continue
        conditions = rule["conditions"]
        bound: set = set()
        if not isinstance(conditions, list):
            d.add("invalid_structure", path + "/conditions", "conditions must be a list.")
            continue
        if not conditions:
            d.add("empty_conditions", path + "/conditions", "A rule has at least one condition.")
        if len(conditions) > MAX_CONDITIONS:
            d.add("resource_limit", path + "/conditions", f"A rule has more than {MAX_CONDITIONS} conditions.")
        for j, atom in enumerate(conditions):
            c.atom(atom, f"{path}/conditions/{j}", variables_allowed=True, scope=bound, use=True)
        head: set = set()
        c.atom(rule["conclusion"], path + "/conclusion", variables_allowed=True, scope=head, use=False)
        conclusion = rule["conclusion"]
        if isinstance(conclusion, dict) and isinstance(conclusion.get("relation"), str):
            c.defined.add(conclusion["relation"])
            for k, value in enumerate(conclusion.get("arguments") or []):
                if _is_variable(value) and isinstance(value.get("variable"), str) and value["variable"] not in bound:
                    d.add("unbound_conclusion_variable", f"{path}/conclusion/arguments/{k}",
                          f"Variable {value['variable']} does not appear in rule conditions.")

    path = "/query"                                                    # L05, L09
    if _closed(query, ("conditions", "return"), path, "The query", d):
        conditions, returned = query["conditions"], query["return"]
        scope: set = set()
        if not isinstance(conditions, list):
            d.add("invalid_structure", path + "/conditions", "conditions must be a list.")
        else:
            if not conditions:
                d.add("empty_conditions", path + "/conditions", "The query has at least one condition.")
            if len(conditions) > MAX_CONDITIONS:
                d.add("resource_limit", path + "/conditions", f"The query has more than {MAX_CONDITIONS} conditions.")
            for j, atom in enumerate(conditions):
                c.atom(atom, f"{path}/conditions/{j}", variables_allowed=True, scope=scope, use=True)
        if not isinstance(returned, list) or any(not isinstance(r, str) or not r for r in returned):
            d.add("invalid_structure", path + "/return", "return is a list of variable names (nonempty strings).")
        else:
            seen: set = set()
            for k, name in enumerate(returned):
                if name in seen:
                    d.add("duplicate_return_variable", f"{path}/return/{k}", f"Variable {name} is returned twice.")
                elif name not in scope:
                    d.add("unknown_return_variable", f"{path}/return/{k}", f"Variable {name} does not occur in the query.")
                seen.add(name)

    for name, where in c.used:                                         # L07
        if name not in c.defined:
            d.add("undefined_relation", where, f"Relation {name} is defined by no fact and no rule conclusion.")
    return {"valid": not d.errors, "errors": d.errors}
