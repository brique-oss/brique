# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""ZT01-ZT28 of reasoning_z3.md (section 2.8), through the capacities constraint.solve and constraint.validate, against the real Z3."""
import asyncio
import copy
import os
import sys
import unittest
from fractions import Fraction
from unittest import mock

HERE = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
sys.path.insert(0, HERE)
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "..", "..", "..", "..", "wrapper", "python", "lib")))

from constraint_solve import constraint_solve  # noqa: E402
from constraint_validate import constraint_validate  # noqa: E402
from wrapper.errors import CapacityCallError  # noqa: E402


def V(name):
    return {"variable": name}


def O(op, *args):
    return {"operator": op, "arguments": list(args)}


def R(text):
    return {"rational": text}


def C(cid, expression):
    return {"id": cid, "expression": expression}


def P(variables, constraints, **extra):
    return dict({"variables": [{"name": n, "type": t} for n, t in variables], "constraints": constraints}, **extra)


def solve(problem, **params):
    return asyncio.run(constraint_solve(dict(params, problem=problem)))


def validate(problem):
    return asyncio.run(constraint_validate({"problem": problem}))


def codes(report):
    return [e["code"] for e in report["errors"]]


ALLOCATION = P([("a", "integer"), ("b", "integer")],
               [C("total", O("equal", O("add", V("a"), V("b")), 100)), C("minimum_a", O("greater_or_equal", V("a"), 30)),
                C("minimum_b", O("greater_or_equal", V("b"), 50))])


def value(v):
    return Fraction(v["rational"]) if isinstance(v, dict) else Fraction(v)


class Satisfiability(unittest.TestCase):
    def test_zt01_feasible_integers(self):
        out = solve(ALLOCATION)
        m = out["model"]
        self.assertEqual((out["mode"], out["status"]), ("satisfiability", "sat"))
        self.assertTrue(m["a"] + m["b"] == 100 and m["a"] >= 30 and m["b"] >= 50 and isinstance(m["a"], int))

    def test_zt02_zt15_inconsistent_constraints_and_their_core(self):
        p = copy.deepcopy(ALLOCATION)
        p["constraints"][1] = C("minimum_a", O("greater_or_equal", V("a"), 70))
        out = solve(p)
        self.assertEqual((out["status"], out["model"]), ("unsat", None))
        self.assertTrue(set(out["unsat_core"]) <= {"total", "minimum_a", "minimum_b"} and out["unsat_core"])
        sub = dict(p, constraints=[c for c in p["constraints"] if c["id"] in out["unsat_core"]])
        self.assertEqual(solve(sub)["status"], "unsat")                       # the core is jointly unsatisfiable

    def test_zt03_booleans(self):
        out = solve(P([("x", "boolean"), ("y", "boolean")], [C("one", O("or", V("x"), V("y"))), C("not_x", O("not", V("x")))]))
        self.assertEqual((out["status"], out["model"]), ("sat", {"x": False, "y": True}))

    def test_zt04_zt05_mixed_logic_numbers_and_conditionals(self):
        p = P([("open", "boolean"), ("hours", "integer"), ("cost", "integer")],
              [C("rule", O("implies", V("open"), O("greater_or_equal", V("hours"), 8))),
               C("price", O("equal", V("cost"), O("if_then_else", V("open"), O("multiply", 10, V("hours")), 0))),
               C("must_open", O("equal", V("open"), True)), C("cap", O("less_or_equal", V("hours"), 8))])
        out = solve(p)
        self.assertEqual((out["status"], out["model"]), ("sat", {"open": True, "hours": 8, "cost": 80}))

    def test_zt06_zt26_an_exact_third(self):
        out = solve(P([("x", "real")], [C("third", O("equal", O("multiply", 3, V("x")), 1))]))
        self.assertEqual(out["model"], {"x": {"rational": "1/3"}})
        whole = solve(P([("x", "real")], [C("two", O("equal", V("x"), 2))]))
        self.assertEqual(whole["model"], {"x": {"rational": "2/1"}})              # a real keeps its rational form

    def test_zt27_strict_inequality_is_preserved(self):
        out = solve(P([("x", "integer")], [C("lt", O("less_than", V("x"), 5)), C("ge", O("greater_or_equal", V("x"), 4))]))
        self.assertEqual(out["model"], {"x": 4})
        self.assertEqual(solve(P([("x", "integer")], [C("lt", O("less_than", V("x"), 5)), C("ge", O("greater_or_equal", V("x"), 5))]))["status"], "unsat")

    def test_zt24_an_incompatible_but_valid_candidate(self):
        p = P([("x", "integer")], [C("a", O("greater_than", V("x"), 1)), C("b", O("less_than", V("x"), 0))])
        self.assertEqual(validate(p), {"valid": True, "errors": []})
        self.assertEqual(solve(p)["status"], "unsat")


class Optimization(unittest.TestCase):
    def test_zt07_the_allocation_optimum(self):
        out = solve(dict(ALLOCATION, objectives=[{"direction": "maximize", "expression": V("a")}]))
        self.assertEqual((out["mode"], out["status"], out["model"], out["objective_values"], out["objective_bounds"]),
                         ("optimization", "optimal", {"a": 50, "b": 50}, [50], [{"lower": 50, "upper": 50}]))

    def test_zt08_an_attained_real_minimum(self):
        out = solve(P([("x", "real")], [C("ge", O("greater_or_equal", V("x"), R("3/2")))], objectives=[{"direction": "minimize", "expression": V("x")}]))
        self.assertEqual((out["status"], out["model"], out["objective_values"]), ("optimal", {"x": {"rational": "3/2"}}, [{"rational": "3/2"}]))

    def test_zt09_lexicographic_priorities(self):
        p = P([("a", "integer"), ("b", "integer")],
              [C("budget", O("less_or_equal", O("add", V("a"), V("b")), 10)), C("pa", O("greater_or_equal", V("a"), 0)),
               C("pb", O("greater_or_equal", V("b"), 0)), C("acap", O("less_or_equal", V("a"), 7))],
              objectives=[{"direction": "maximize", "expression": V("a")}, {"direction": "maximize", "expression": V("b")}])
        out = solve(p)
        self.assertEqual((out["status"], out["model"], out["objective_values"]), ("optimal", {"a": 7, "b": 3}, [7, 3]))

    def test_zt10_unbounded(self):
        out = solve(P([("x", "real")], [C("ge", O("greater_or_equal", V("x"), 0))], objectives=[{"direction": "maximize", "expression": V("x")}]))
        self.assertEqual((out["status"], out["objective_bounds"][0]["upper"]), ("unbounded", {"infinity": "positive"}))

    def test_zt11_an_unattained_strict_bound(self):
        out = solve(P([("x", "real")], [C("lt", O("less_than", V("x"), 5))], objectives=[{"direction": "maximize", "expression": V("x")}]))
        self.assertEqual(out["status"], "bound_not_attained")
        upper = out["objective_bounds"][0]["upper"]
        self.assertEqual(upper["finite"], {"rational": "5/1"})
        self.assertNotEqual(upper["epsilon"], {"rational": "0/1"})
        attained = solve(P([("x", "real")], [C("le", O("less_or_equal", V("x"), 5))], objectives=[{"direction": "maximize", "expression": V("x")}]))
        self.assertEqual((attained["status"], attained["model"]), ("optimal", {"x": {"rational": "5/1"}}))

    def test_zt25_an_unbounded_first_objective_never_reports_a_global_optimum(self):
        p = P([("x", "real"), ("y", "real")], [C("ge", O("greater_or_equal", V("x"), 0)), C("y", O("less_or_equal", V("y"), 3))],
              objectives=[{"direction": "maximize", "expression": V("x")}, {"direction": "maximize", "expression": V("y")}])
        out = solve(p)
        self.assertEqual((out["status"], out["objective_bounds"][1]), ("unbounded", {"lower": None, "upper": None}))


class Verification(unittest.TestCase):
    def test_zt12_a_verified_property(self):
        out = solve(dict(ALLOCATION, property=O("greater_or_equal", V("a"), 30)))
        self.assertEqual((out["mode"], out["status"], out["model"]), ("verification", "verified", None))

    def test_zt13_a_counterexample_witness(self):
        out = solve(dict(ALLOCATION, property=O("greater_or_equal", V("a"), 40)))
        m = out["model"]
        self.assertEqual(out["status"], "counterexample")
        self.assertTrue(m["a"] + m["b"] == 100 and m["a"] >= 30 and m["b"] >= 50 and not m["a"] >= 40)

    def test_zt14_inconsistent_assumptions_are_never_verified(self):
        p = copy.deepcopy(ALLOCATION)
        p["constraints"][1] = C("minimum_a", O("greater_or_equal", V("a"), 70))
        out = solve(dict(p, property=O("greater_or_equal", V("a"), 0)))
        self.assertEqual(out["status"], "inconsistent_assumptions")
        self.assertTrue(out["unsat_core"])


class Validation(unittest.TestCase):
    def test_zt16_zt17_zt18_zt19_and_the_other_rules(self):
        cases = [
            (P([("a", "integer")], [C("c", O("greater_than", V("quantity_b"), 1))]), "undefined_variable"),
            (P([("a", "integer"), ("f", "boolean")], [C("c", O("equal", V("a"), V("f")))]), "type_mismatch"),
            (P([("a", "integer"), ("b", "integer")], [C("c", O("equal", O("multiply", V("a"), V("b")), 4))]), "nonlinear_expression"),
            (dict(ALLOCATION, objectives=[{"direction": "maximize", "expression": V("a")}], property=O("greater_than", V("a"), 0)), "conflicting_resolution_modes"),
            (P([("a", "integer"), ("a", "real")], []), "duplicate_variable"),
            (P([("a", "complex")], []), "unsupported_type"),
            (P([("a", "integer")], [C("c", O("power", V("a"), 2))]), "unsupported_operator"),
            (P([("a", "integer")], [C("c", O("not", V("a"), V("a")))]), "invalid_arity"),
            (P([("a", "integer")], [C("c", V("a"))]), "non_boolean_constraint"),
            (dict(P([("f", "boolean")], []), objectives=[{"direction": "minimize", "expression": V("f")}]), "non_numeric_objective"),
            (dict(P([("a", "integer")], []), property=O("add", V("a"), 1)), "non_boolean_property"),
            (P([("a", "integer")], [C("c", O("greater_than", V("a"), 1)), C("c", O("less_than", V("a"), 9))]), "duplicate_constraint_id"),
            (P([("a", "real")], [C("c", O("greater_than", V("a"), 1.5))]), "invalid_numeric_constant"),
            (P([("a", "real")], [C("c", O("greater_than", V("a"), R("1/0")))]), "invalid_numeric_constant"),
            (dict(P([("a", "integer")], []), code="import os"), "unsupported_construct"),
            ({"variables": []}, "invalid_structure"),
        ]
        for bad, code in cases:
            with self.subTest(code=code):
                report = validate(bad)
                self.assertFalse(report["valid"])
                self.assertIn(code, codes(report))
        self.assertEqual(validate(cases[0][0])["errors"][0]["path"], "/constraints/0/expression/arguments/0")

    def test_zt23_validate_never_checks_satisfiability(self):
        import z3
        with mock.patch.object(z3.Solver, "check", side_effect=AssertionError("a check ran")), \
             mock.patch.object(z3.Optimize, "check", side_effect=AssertionError("a check ran")):
            self.assertEqual(validate(dict(ALLOCATION, objectives=[{"direction": "maximize", "expression": V("a")}])), {"valid": True, "errors": []})

    def test_zt28_arbitrary_names_do_not_execute_code(self):
        names = ["__import__('os').system('x')", "a; rm -rf /", "Int('x')", "v0", "c0"]
        p = P([(n, "integer") for n in names], [C(f"k{i}", O("equal", V(n), i)) for i, n in enumerate(names)])
        out = solve(p)
        self.assertEqual((out["status"], out["model"]), ("sat", {n: i for i, n in enumerate(names)}))   # no collision with internal labels

    def test_an_invalid_problem_is_a_normal_result(self):
        out = solve(P([("a", "integer")], [C("c", O("greater_than", V("b"), 1))]))
        self.assertEqual((out["mode"], out["status"], codes(out)), (None, "invalid_problem", ["undefined_variable"]))

    def test_the_candidate_is_never_changed_and_parameters_are_checked(self):
        p = dict(ALLOCATION, objectives=[{"direction": "maximize", "expression": V("a")}])
        before = copy.deepcopy(p)
        validate(p)
        solve(p)
        self.assertEqual(p, before)
        for params in ({"timeout_ms": 0}, {"timeout_ms": 10 ** 7}, {"timeout_ms": True}):
            with self.subTest(params=params):
                with self.assertRaises(CapacityCallError):
                    solve(ALLOCATION, **params)


class Limits(unittest.TestCase):
    def test_zt20_a_timeout_is_unknown(self):
        n = 60                                                              # a hard pigeonhole-like integer problem
        variables = [(f"x{i}", "integer") for i in range(n)]
        constraints = [C(f"r{i}", O("and", O("greater_or_equal", V(f"x{i}"), 0), O("less_than", V(f"x{i}"), n - 1))) for i in range(n)]
        constraints += [C(f"d{i}_{j}", O("not_equal", V(f"x{i}"), V(f"x{j}"))) for i in range(n) for j in range(i + 1, n)]
        out = solve(P(variables, constraints), timeout_ms=50)
        self.assertIn(out["status"], ("unknown",))
        self.assertTrue(out["reason"])

    def test_zt21_zt22_sequential_and_concurrent_calls_are_isolated(self):
        async def many():
            return await asyncio.gather(*[constraint_solve({"problem": P([("x", "integer")], [C("eq", O("equal", V("x"), i))])}) for i in range(8)])
        self.assertEqual([o["model"] for o in asyncio.run(many())], [{"x": i} for i in range(8)])
        self.assertEqual(solve(P([("x", "integer")], [C("eq", O("equal", V("x"), 1))]))["model"], {"x": 1})


if __name__ == "__main__":
    unittest.main()
