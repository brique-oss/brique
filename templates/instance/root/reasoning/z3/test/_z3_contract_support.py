from __future__ import annotations

import asyncio
import copy
import json
import unittest
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngine


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


def variable(name):
    return {"variable": name}


def operation(operator, *arguments):
    return {"operator": operator, "arguments": list(arguments)}


def constraint(identifier, expression):
    return {"id": identifier, "expression": expression}


def problem(variables, constraints, **extra):
    return {"variables": [{"name": name, "type": kind} for name, kind in variables], "constraints": constraints, **extra}


class Z3RuntimeUnavailableContract(unittest.IsolatedAsyncioTestCase):
    async def assert_technical_failure(self, capacity_ref, params):
        engine = FakeEngine()

        async def without_runtime(wrapper):
            shadow = wrapper.work / "missing-runtime"
            shadow.mkdir()
            (shadow / "z3.py").write_text("raise ImportError('contract: Z3 runtime unavailable')\n", encoding="utf-8")
            wrapper.config["run"]["env"]["PYTHONPATH"] = str(shadow)

        try:
            try:
                await engine.launch_wrapper(INSTANCE_ROOT, capacity_ref, prepare=without_runtime)
            except RuntimeError as exc:
                self.assertIn("Z3 runtime unavailable", str(exc))
            else:
                port = engine.port("contract", capacity_ref.rpartition("/")[0])
                response = await port.call_capacity_response(capacity_ref, params)
                self.assertEqual((response["status"], response["error"]["code"]), ("error", "internal"))
        finally:
            await engine.close()
