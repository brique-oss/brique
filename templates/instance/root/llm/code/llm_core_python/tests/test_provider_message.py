# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""The provider's own message is passed on, cleaned of secrets and bounded (decision C of review K-05);
code/llm_core_rust/provider_sdk.rs has the same cases."""
import os
import sys
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
for path in (os.path.normpath(os.path.join(HERE, "..", "..", "..", "..", "..", "wrapper", "python", "lib")),
             os.path.normpath(os.path.join(HERE, ".."))):
    if path not in sys.path:
        sys.path.insert(0, path)

from provider_sdk import _clean_provider_message, _provider_error, _provider_message_of  # noqa: E402

KEY = "sk-ant-api03-ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789abcdef"


class _Refusal(Exception):
    def __init__(self, body):
        super().__init__("BadRequestError")
        self.body = body


class ProviderMessage(unittest.TestCase):
    def test_the_message_of_the_provider_reaches_the_caller(self):
        message = _provider_message_of(_Refusal({"type": "error", "error": {"type": "invalid_request_error",
                                                                             "message": "temperature: not supported for this model"}}), [KEY])
        self.assertEqual(message, "temperature: not supported for this model")
        error = _provider_error(400, message)
        self.assertEqual((error.code, error.details), ("inference", {"reason": "provider_refused", "status": 400,
                                                                     "provider_message": message}))
        self.assertEqual(_provider_message_of(_Refusal('{"error": "model gone"}'), [KEY]), "model gone")

    def test_a_secret_never_leaves(self):
        self.assertEqual(_clean_provider_message(f"invalid x-api-key {KEY}", [KEY]), "invalid x-api-key [redacted]")
        self.assertEqual(_clean_provider_message("Authorization: Bearer abc.def", []), "Authorization: Bearer [redacted]")
        self.assertEqual(_clean_provider_message("token " + "a" * 40 + " refused", []), "token [redacted] refused")
        self.assertEqual(_clean_provider_message("  two\n\nlines  ", []), "two lines")
        self.assertEqual(len(_clean_provider_message("word " * 200, [])), 300)


if __name__ == "__main__":
    unittest.main()
