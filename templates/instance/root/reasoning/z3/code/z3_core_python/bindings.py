# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
from __future__ import annotations

import importlib.util
from pathlib import Path
from typing import Any

THIS_DIR = Path(__file__).resolve().parent


def _load(rel_path: str, symbol: str):
    p = THIS_DIR / rel_path
    spec = importlib.util.spec_from_file_location(p.stem, p)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return getattr(module, symbol)


constraint_validate = _load("constraint_validate.py", "constraint_validate")
constraint_solve = _load("constraint_solve.py", "constraint_solve")
constraint_prepare_step = _load("constraint_prepare_step.py", "constraint_prepare_step")


def build_bindings(runtime) -> dict[str, Any]:
    return {
        "capacities": {
            ("", "constraint.validate"): constraint_validate,
            ("", "constraint.solve"): constraint_solve,
            ("", "constraint.prepare_step"): constraint_prepare_step,
        },
        "matters": {},
        "shutdown": [],
    }
