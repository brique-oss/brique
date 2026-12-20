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


def atom(relation, *arguments):
    return {"relation": relation, "arguments": list(arguments)}


def rule(conclusion, *conditions):
    return {"conclusion": conclusion, "conditions": list(conditions)}


def problem(facts, rules, conditions, returned=()):
    return {"facts": facts, "rules": rules, "query": {"conditions": conditions, "return": list(returned)}}


class PrologRuntimeUnavailableContract(unittest.IsolatedAsyncioTestCase):
    async def assert_technical_failure(self, capacity_ref, params):
        engine = FakeEngine()

        async def without_runtime(wrapper):
            shadow = wrapper.work / "missing-runtime"
            shadow.mkdir()
            (shadow / "janus_swi.py").write_text("raise ImportError('contract: Prolog runtime unavailable')\n", encoding="utf-8")
            wrapper.config["run"]["env"]["PYTHONPATH"] = str(shadow)

        try:
            await engine.launch_wrapper(INSTANCE_ROOT, capacity_ref, prepare=without_runtime)
            port = engine.port("contract", capacity_ref.rpartition("/")[0])
            response = await port.call_capacity_response(capacity_ref, params)
            self.assertEqual((response["status"], response["error"]["code"]), ("error", "internal"))
            self.assertNotIn("payload", response)
        finally:
            await engine.close()
