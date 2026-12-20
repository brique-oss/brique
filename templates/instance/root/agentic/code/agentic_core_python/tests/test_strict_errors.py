# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""The agentic core decides on the reason of an error, never on the words of its message (review X3-10, X3-13);
code/agentic_core_rust/substrate/requirement.rs follows the same rule."""

import asyncio
import os
import sys
import unittest

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
from substrate import requirement  # noqa: E402
from substrate.errors import EngineError, NotFound  # noqa: E402


class _Port:
    def __init__(self, error) -> None:
        self.error = error

    async def call_capacity(self, ref, params, **_):
        raise self.error


class StrictErrors(unittest.TestCase):
    def call(self, error):
        return asyncio.run(requirement.reflexive(_Port(error), "/root/x", "read.state", {}))

    def test_an_absent_context_is_known_by_its_reason(self) -> None:
        with self.assertRaises(NotFound):
            self.call(EngineError("unavailable", "context_unreachable", "no route"))

    def test_a_stopped_context_is_not_an_absent_one_whatever_its_message_says(self) -> None:
        with self.assertRaises(EngineError) as caught:
            self.call(EngineError("unavailable", "context_stopped", "context /root/x is unreachable while it stops"))
        self.assertNotIsInstance(caught.exception, NotFound)


if __name__ == "__main__":
    unittest.main()
