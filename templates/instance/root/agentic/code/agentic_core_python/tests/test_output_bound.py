# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""A pilot output holds at most 32 intentions (/root/agentic/decision/schema/pilot_output, max_count), as in the Rust core."""

import os
import sys
import unittest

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
sys.path.insert(0, os.path.normpath(os.path.join(HERE, "..", "..", "..", "decision", "code", "agentic_core_python")))

from decision_validate import MAX_INTENTIONS, validate_output  # noqa: E402
from substrate.errors import InvalidRequest  # noqa: E402


def output(count):
    return {"intentions": [{"id": f"i{n}", "target_capacity": "/root/agentic/mailbox/mailbox.send", "parameters": {}, "await_response": False}
                           for n in range(count)]}


def problems(count):
    try:
        validate_output(output(count))
    except InvalidRequest as refused:
        return str(refused)
    return ""


class OutputBound(unittest.TestCase):
    def test_more_intentions_than_the_bound_is_an_invalid_output(self):
        self.assertEqual(MAX_INTENTIONS, 32)
        self.assertIn("at most 32 intentions per output, got 33", problems(33))
        self.assertNotIn("at most", problems(32))


if __name__ == "__main__":
    unittest.main()
