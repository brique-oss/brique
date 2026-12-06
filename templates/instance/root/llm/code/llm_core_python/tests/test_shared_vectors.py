# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""The shared corpus root/llm/vectors/llm_adapters.json: this implementation answers every case as recorded, the key order of an
object included. The Rust implementation (code/llm_core_rust) runs the same corpus. Run from the instance venv:

    python -m unittest discover -s root/llm/code/llm_core_python/tests
"""
import copy
import importlib.util
import json
import os
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
RECORDER = os.path.normpath(os.path.join(HERE, "..", "..", "..", "vectors", "record_vectors.py"))
spec = importlib.util.spec_from_file_location("record_vectors", RECORDER)
vectors = importlib.util.module_from_spec(spec)
spec.loader.exec_module(vectors)


def text(value):
    return json.dumps(value, ensure_ascii=False)


class SharedVectors(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        with open(vectors.CORPUS, encoding="utf-8") as handle:
            cls.corpus = json.load(handle)

    def check(self, section, compute):
        cases = self.corpus[section]
        self.assertTrue(cases, section)
        for case in cases:
            with self.subTest(section=section, case=case.get("name", case)):
                self.assertEqual(text(compute(copy.deepcopy(case))), text(case["expect"]))

    def test_requests(self):
        self.check("adapt", lambda c: vectors.outcome(vectors.ADAPTERS[c["provider"]]._adapt_request, c["request"]))

    def test_responses(self):
        def normalize(c):
            extra = [c["native_tools"]] if c["provider"] == "anthropic" else ([c["provider"]] if c["provider"] in ("mistral", "scaleway") else [])
            return vectors.outcome(vectors.ADAPTERS[c["provider"]]._normalize_response, c["response"], c["duration_ms"], c["format"], *extra)
        self.check("normalize", normalize)

    def test_token_count_bodies(self):
        self.check("token_count_body", lambda c: vectors.outcome(vectors.token_count_body, c["request"]))

    def test_native_tools(self):
        self.check("uses_native_tools", lambda c: vectors.module("native_tools").uses_native_tools(c["request"]))

    def test_retries(self):
        self.assertEqual(self.corpus["retriable_status"], sorted(vectors.RETRY.RETRIABLE_STATUS))
        self.check("retry_delay", lambda c: vectors.RETRY.delay_s(c["attempt"], c["retry_after"]))
        self.check("retry", vectors.run_retry)


if __name__ == "__main__":
    unittest.main()
