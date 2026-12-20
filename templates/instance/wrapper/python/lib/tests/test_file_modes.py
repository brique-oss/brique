# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""Files a wrapper writes are readable by their owner only, and hold JSON (Wrapper.md section 14.1.5, vector V9)."""

import json
import os
import stat
import tempfile
import unittest
from pathlib import Path

from wrapper.files import write_json_atomic
from wrapper.transit import TransitService


class FileModeTests(unittest.TestCase):
    def setUp(self) -> None:
        self.previous = os.umask(0o022)

    def tearDown(self) -> None:
        os.umask(self.previous)

    def test_an_atomic_write_is_private_to_its_owner(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            target = Path(tmp) / "state.json"
            write_json_atomic(target, {"a": 1})
            self.assertEqual(stat.S_IMODE(target.stat().st_mode), 0o600)
            self.assertEqual(json.loads(target.read_text(encoding="utf-8")), {"a": 1})

    def test_a_value_that_is_not_json_is_refused_and_leaves_nothing(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            target = Path(tmp) / "state.json"
            write_json_atomic(target, {"a": 1})
            for value in ({"nan": float("nan")}, {"inf": float("inf")}):
                with self.assertRaises(ValueError):
                    write_json_atomic(target, value)
            self.assertEqual(json.loads(target.read_text(encoding="utf-8")), {"a": 1})
            self.assertEqual(sorted(p.name for p in Path(tmp).iterdir()), ["state.json"])

    def test_a_transit_file_is_private_to_its_owner(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            service = TransitService("w1", Path(tmp) / "tmp" / "wrapper_w1" / "transit")
            ref = service.files.write({"large": "x" * 100})
            self.assertEqual(stat.S_IMODE(Path(ref["@file"]).stat().st_mode), 0o600)


if __name__ == "__main__":
    unittest.main()
