# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""The model_configuration Matter is read the same way by both Wrappers; code/llm_core_rust/model_configuration.rs
has the same cases."""
import os
import sys
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
for path in (os.path.normpath(os.path.join(HERE, "..", "..", "..", "..", "..", "wrapper", "python", "lib")),
             os.path.normpath(os.path.join(HERE, ".."))):
    if path not in sys.path:
        sys.path.insert(0, path)

from model_configuration import validate  # noqa: E402
from wrapper.errors import CapacityCallError  # noqa: E402

BASE = {"default_provider": "anthropic", "providers": {"anthropic": {"levels": {"fast": {"model": "claude-haiku-4-5"}}}}}


class ModelConfiguration(unittest.TestCase):
    def test_a_shared_configuration_is_accepted(self):
        provider, level, levels, _, _ = validate(BASE, 1)
        self.assertEqual((provider, level, levels[("anthropic", "fast")]["model"]), ("anthropic", "fast", "claude-haiku-4-5"))

    def test_a_per_wrapper_variant_is_refused(self):
        with self.assertRaises(CapacityCallError):
            validate({**BASE, "overrides": {"rust": {"default_level": "deep"}}}, 1)


if __name__ == "__main__":
    unittest.main()
