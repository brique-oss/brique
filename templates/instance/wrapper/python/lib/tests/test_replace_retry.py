# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""On Windows a file another process reads cannot be replaced until it is closed: the replacement is retried, as in the
engine and every runtime, and another error is raised at once."""

import os
import sys
import unittest

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))

from wrapper.files import REPLACE_DELAYS_S, replace_retrying  # noqa: E402


class Held(OSError):
    pass


class ReplaceRetryTest(unittest.TestCase):
    def test_retried_while_held_then_replaced(self):
        attempts, slept = [], []

        def replace(_source, _target):
            attempts.append(1)
            if len(attempts) < 3:
                raise Held("held open")

        replace_retrying("a", "b", replace=replace, held=lambda e: isinstance(e, Held), sleep=slept.append)
        self.assertEqual(len(attempts), 3)
        self.assertEqual(slept, [0.005, 0.01])

    def test_a_file_never_released_is_reported(self):
        attempts = []

        def replace(_source, _target):
            attempts.append(1)
            raise Held("held open")

        with self.assertRaises(Held):
            replace_retrying("a", "b", replace=replace, held=lambda e: isinstance(e, Held), sleep=lambda _d: None)
        self.assertEqual(len(attempts), len(REPLACE_DELAYS_S) + 1)

    def test_another_error_is_raised_at_once(self):
        attempts = []

        def replace(_source, _target):
            attempts.append(1)
            raise FileNotFoundError("gone")

        with self.assertRaises(FileNotFoundError):
            replace_retrying("a", "b", replace=replace, held=lambda e: isinstance(e, Held), sleep=lambda _d: None)
        self.assertEqual(len(attempts), 1)


if __name__ == "__main__":
    unittest.main()
