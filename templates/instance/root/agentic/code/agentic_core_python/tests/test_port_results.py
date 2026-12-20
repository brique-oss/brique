# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""The result of a call is read like parameters (Wrapper.md section 17.3, X4-12): its transit references are resolved once, whatever
the form the callee chose, as the Rust core does. "@matter" stays as it came."""

import os
import sys
import tempfile
import unittest
from pathlib import Path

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

from substrate.port import BriquePort  # noqa: E402
from wrapper.transit import TransitService  # noqa: E402


class _Outbound:
    def __init__(self, payload):
        self.payload, self.sent = payload, []

    async def emit_and_wait(self, **kw):
        self.sent.append(kw)
        return {"kind": "response", "response": {"intention_id": "i", "status": "ok", "payload": self.payload}}


class _Runtime:
    def __init__(self, transit, payload):
        self.transit = transit
        self.outbound = _Outbound(payload)


class CallResults(unittest.IsolatedAsyncioTestCase):
    async def test_the_references_of_a_result_are_resolved_once(self):
        with tempfile.TemporaryDirectory() as tmp:
            transit = TransitService("agentic_core_python", Path(tmp).resolve() / "tmp" / "wrapper_agentic_core_python" / "transit")
            large = {"text": "x" * 100_000}
            ref = transit.files.write(large)
            element = transit.files.write("an element")
            matters = {"prompt": {"context": "/root", "id": "m1"}}
            payload = {"response": ref, "parts": ["plain", element], "provider": "fake", "@matter": matters}
            out = await BriquePort(_Runtime(transit, payload), "test").call_capacity("/root/llm/infer", {})
            self.assertEqual(out["response"], large)
            self.assertEqual(out["parts"], ["plain", "an element"])
            self.assertEqual((out["provider"], out["@matter"]), ("fake", matters))
            self.assertFalse(Path(ref["@file"]).exists())                   # consumed: the file is gone
            self.assertFalse(Path(element["@file"]).exists())

    async def test_a_result_without_reference_is_returned_as_it_is(self):
        with tempfile.TemporaryDirectory() as tmp:
            transit = TransitService("agentic_core_python", Path(tmp).resolve() / "tmp" / "wrapper_agentic_core_python" / "transit")
            payload = {"response": {"text": "short"}, "count": 2}
            out = await BriquePort(_Runtime(transit, payload), "test").call_capacity("/root/llm/infer", {})
            self.assertEqual(out, payload)


if __name__ == "__main__":
    unittest.main()
