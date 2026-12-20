# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

import asyncio
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from substrate import liveness  # noqa: E402
from substrate.errors import EngineError, NotFound  # noqa: E402


class _Port:
    wrapper_name = "agentic_core_python"

    def __init__(self, outcome) -> None:
        self.outcome = outcome

    async def call_capacity(self, target, params):
        if isinstance(self.outcome, Exception):
            raise self.outcome
        return self.outcome


class LivenessTest(unittest.TestCase):
    """A run held by the other core is dead only on a positive answer (review X3-13)."""

    def alive(self, outcome) -> bool:
        return asyncio.run(liveness.is_alive(_Port(outcome), "c1", "run_1@agentic_core_rust"))

    def test_a_run_is_dead_only_on_a_positive_answer(self) -> None:
        self.assertFalse(self.alive({"live": False}))
        self.assertFalse(self.alive(NotFound("no such wrapper")))
        self.assertTrue(self.alive({"live": True}))

    def test_a_refusal_that_says_nothing_about_the_run_leaves_it_alive(self) -> None:
        for refusal in (EngineError("unauthorized", "capability_denied", "denied"),
                        EngineError("internal", "internal", "failed"),
                        EngineError("unavailable", "wrapper_starting", "starting")):
            self.assertTrue(self.alive(refusal), refusal)


if __name__ == "__main__":
    unittest.main()
