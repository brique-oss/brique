# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""An untyped failure is answered with an error_id kept with its text in unexpected_errors.jsonl; a typed error is the
caller's answer and is not written (decision C of review K-05). code/llm_core_rust/bindings.rs follows the same rule."""
import asyncio
import json
import os
import sys
import tempfile
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
for path in (os.path.normpath(os.path.join(HERE, "..", "..", "..", "..", "..", "wrapper", "python", "lib")),
             os.path.normpath(os.path.join(HERE, ".."))):
    if path not in sys.path:
        sys.path.insert(0, path)

from bindings import recorded  # noqa: E402
from wrapper.errors import CapacityCallError  # noqa: E402


class Recorded(unittest.TestCase):
    def test_an_untyped_failure_keeps_its_text_under_the_error_id_of_its_answer(self):
        async def broken(runtime, params):
            raise ValueError("Anthropic requires max_tokens")

        async def refused(runtime, params):
            raise CapacityCallError("inference", "The provider reported a rate or quota limit", {"reason": "rate_limit"})

        with tempfile.TemporaryDirectory() as workdir:
            os.environ["BRIQUE_WORKDIR"] = workdir
            try:
                with self.assertRaises(CapacityCallError) as caught:
                    asyncio.run(recorded(broken)(None, {}))
                self.assertEqual((caught.exception.code, caught.exception.reason), ("internal", "wrapper_capacity_failed"))
                with self.assertRaises(CapacityCallError):
                    asyncio.run(recorded(refused)(None, {}))
                with open(os.path.join(workdir, "unexpected_errors.jsonl"), encoding="utf-8") as handle:
                    lines = [json.loads(line) for line in handle]
            finally:
                del os.environ["BRIQUE_WORKDIR"]
        self.assertEqual(len(lines), 1)
        self.assertEqual(lines[0]["error_id"], caught.exception.details["error_id"])
        self.assertEqual(lines[0]["error"], "Anthropic requires max_tokens")


if __name__ == "__main__":
    unittest.main()
