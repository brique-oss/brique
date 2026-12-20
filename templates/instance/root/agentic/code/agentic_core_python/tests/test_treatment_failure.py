# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""Any unexpected error of a step of the chain is a failure of the treatment (counted, the message parked at the third), and
intention parameters that are not an object read as {} where the policy looks into them, as in the Rust core (review J1-01)."""

import asyncio
import os
import sys
import unittest
from types import SimpleNamespace
from unittest import mock

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, os.path.dirname(HERE))


def _wrapper_lib():
    here = os.path.abspath(HERE)
    while here != os.path.dirname(here):
        candidate = os.path.join(here, "wrapper", "python", "lib")
        if os.path.isfile(os.path.join(candidate, "wrapper", "__init__.py")):
            return candidate
        here = os.path.dirname(here)
    raise RuntimeError("wrapper/python/lib not found above the tests")


sys.path.insert(0, _wrapper_lib())

import pilot_activate  # noqa: E402
from substrate import memory  # noqa: E402


class _Port:
    """Only what _drive reads before the step: the runtime, owned by this run, with a message in progress."""

    async def matter_read(self, matter_id, context=None):
        return SimpleNamespace(content={"run_id": "run-1", "status": "running", "current_message_id": "m1", "active_wait_groups": []})


class TreatmentFailure(unittest.TestCase):
    def test_an_unexpected_error_of_a_step_is_a_failure_of_the_treatment(self):
        ctx = pilot_activate.Ctx(_Port(), "c1", SimpleNamespace(runtime="rt", continuity="ct", mailbox="mb"), {})
        ctx.run_id, ctx.capacity_ref = "run-1", {"capacity": "/root/x/decide"}
        failed = []

        async def fail(_ctx, message_id, exc):
            failed.append((message_id, type(exc).__name__))
            return "idle"

        async def step(*_args):
            raise AttributeError("'str' object has no attribute 'get'")

        async def controls(_ctx):
            return "ok"

        async def no(*_args):
            return False

        with mock.patch.object(pilot_activate, "_controls", controls), \
                mock.patch.object(pilot_activate, "_compaction_required", no), \
                mock.patch.object(pilot_activate, "_chain_step", step), \
                mock.patch.object(pilot_activate, "_fail", fail):
            outcome = asyncio.run(pilot_activate._drive(ctx, recovered=False))
        self.assertEqual(outcome, "idle")
        self.assertEqual(failed, [("m1", "AttributeError")])

    def test_parameters_in_text_read_as_an_empty_object(self):
        for target in ("/root/agentic/runtime/pilot.launch", memory.MEMORIZE):
            with self.subTest(target=target):
                intention = {"target_capacity": target, "parameters": "go", "await_response": False}
                self.assertIsNone(pilot_activate._refusal_of(intention, ["/root/**"], [], [], []))


if __name__ == "__main__":
    unittest.main()
