# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
from __future__ import annotations

import functools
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


logic_validate = _load("logic_validate.py", "logic_validate")
logic_solve = _load("logic_solve.py", "logic_solve")
logic_prepare_step = _load("logic_prepare_step.py", "logic_prepare_step")


def _alive(runtime, capacity):
    """The search may last up to its timeout_ms (60 s at most): the caller hears a `running` every BRIQUE_HEARTBEAT_MS meanwhile."""
    @functools.wraps(capacity)
    async def run(params):
        async with runtime.keepalive():
            return await capacity(params)
    return run


def build_bindings(runtime) -> dict[str, Any]:
    return {
        "capacities": {
            ("", "logic.validate"): logic_validate,
            ("", "logic.solve"): _alive(runtime, logic_solve),
            ("", "logic.prepare_step"): logic_prepare_step,
        },
        "matters": {},
        "shutdown": [],
    }
