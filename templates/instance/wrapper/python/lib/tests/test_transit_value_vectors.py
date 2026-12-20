# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""The shared corpus of single values at the inline limit (wrapper/vectors/transit_values.json): this runtime must agree with the
Go, C++ and Rust ones."""

import json
import os
import tempfile
import unittest
from pathlib import Path

from wrapper.transit import INLINE_LIMIT_BYTES, TransitService, TransitTarget, reference_kind

HERE = Path(__file__).resolve().parent
PATH = Path(os.environ.get("BRIQUE_TRANSIT_VALUE_VECTORS", HERE.parent.parent.parent / "vectors" / "transit_values.json"))
CORPUS = json.loads(PATH.read_text(encoding="utf-8"))
INSTANCE = TransitTarget("/root/other", "cap.remote", "user")       # a capacity of another wrapper of the instance


def make(spec: dict):
    if "text" in spec:
        return spec["text"]["repeat"] * spec["text"]["times"]
    return {"t": spec["object"]["repeat"] * spec["object"]["times"]}


class TransitValueVectorTests(unittest.TestCase):
    def test_the_corpus_limit_is_this_runtime_s(self) -> None:
        self.assertEqual(CORPUS["inline_limit_bytes"], INLINE_LIMIT_BYTES)

    def test_values(self) -> None:
        for case in CORPUS["cases"]:
            with self.subTest(case["name"]), tempfile.TemporaryDirectory() as tmp:
                service = TransitService("w1", Path(tmp) / "tmp" / "wrapper_w1" / "transit")
                value = make(case["value"])
                out = service.emit(value, target=INSTANCE)
                form = "file" if reference_kind(out) == "file" else "inline" if out is value else reference_kind(out)
                self.assertEqual(form, case["form"], case["name"])
                if form == "file":
                    self.assertEqual(service.resolve(out), value, case["name"])


if __name__ == "__main__":
    unittest.main()
