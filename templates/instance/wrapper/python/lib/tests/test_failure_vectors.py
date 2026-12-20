# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""The shared corpus of parameter failures (wrapper/vectors/failures.json): this runtime must agree with the Go, C++ and Rust ones."""

import json
import os
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace

from wrapper.transit import Params, TransitError, TransitService

HERE = Path(__file__).resolve().parent
PATH = Path(os.environ.get("BRIQUE_FAILURE_VECTORS", HERE.parent.parent.parent / "vectors" / "failures.json"))
CORPUS = json.loads(PATH.read_text(encoding="utf-8"))
WRAPPER = CORPUS["wrapper"]


class Instance:
    """A fresh instance whose boundary context is /root, and a directory outside it."""

    def __init__(self) -> None:
        self._root = tempfile.TemporaryDirectory()
        self._outside = tempfile.TemporaryDirectory()
        self.root = Path(self._root.name).resolve()
        self.outside = Path(self._outside.name).resolve()
        self.transit_dir = self.root / "tmp" / f"wrapper_{WRAPPER}" / "transit"
        self.service = TransitService(WRAPPER, self.transit_dir)

    def close(self) -> None:
        self._root.cleanup()
        self._outside.cleanup()

    def path(self, template: str) -> str:
        return (
            template.replace("{transit}", str(self.transit_dir))
            .replace("{root}", str(self.root))
            .replace("{outside}", str(self.outside))
        )

    def prepare(self, case: dict) -> None:
        for template, content in case.get("create", {}).items():
            target = Path(self.path(template))
            target.parent.mkdir(parents=True, exist_ok=True)
            if "hex" in content:
                target.write_bytes(bytes.fromhex(content["hex"].replace(" ", "")))
            else:
                target.write_text(content["text"], encoding="utf-8")
        for template, pointed in case.get("link", {}).items():
            link = Path(self.path(template))
            link.parent.mkdir(parents=True, exist_ok=True)
            link.symlink_to(self.path(pointed))

    def reference(self, case: dict) -> dict:
        return {key: self.path(value) if isinstance(value, str) else value for key, value in case["ref"].items()}


class FailureVectorTests(unittest.IsolatedAsyncioTestCase):
    def check_failure(self, name: str, error: TransitError, expect: dict) -> None:
        self.assertIsInstance(error, TransitError, name)
        self.assertEqual(error.reason, expect["reason"], name)
        self.assertEqual(error.code, expect["code"], name)

    def test_references(self) -> None:
        for case in CORPUS["object"] + CORPUS["file"]:
            name = case["name"]
            with self.subTest(name):
                instance = Instance()
                try:
                    instance.prepare(case)
                    reference = instance.reference(case)
                    if "value" in case:
                        self.assertEqual(instance.service.resolve(reference), case["value"], name)
                        self.assertFalse(Path(reference["@file"]).exists(), f"{name}: the file read is deleted")
                    else:
                        with self.assertRaises(Exception) as raised:
                            instance.service.resolve(reference)
                        self.check_failure(name, raised.exception, case["expect"])
                    if case.get("kept"):
                        instance.service.release(reference)      # a received parameter the capacity did not read
                    for kept in case.get("kept", []):
                        self.assertTrue(Path(instance.path(kept)).exists(), f"{name}: {kept} is kept")
                finally:
                    instance.close()

    async def test_parameters(self) -> None:
        for case in CORPUS["parameter"]:
            name = case["name"]
            with self.subTest(name):
                instance = Instance()
                try:
                    params = Params(case["params"], SimpleNamespace(transit=instance.service))
                    with self.assertRaises(Exception) as raised:
                        await params.value(case["get"])
                    self.check_failure(name, raised.exception, case["expect"])
                finally:
                    instance.close()


if __name__ == "__main__":
    unittest.main()
