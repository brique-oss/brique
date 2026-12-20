from __future__ import annotations

import asyncio
import hashlib
import json
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


INSTANCE_ROOT = Path(__file__).resolve().parents[2]
CONFIGURATION = {
    "default_provider": "anthropic",
    "default_level": "fast",
    "providers": {
        "anthropic": {
            "levels": {
                "fast": {"model": "claude-haiku-test", "effort": "low"},
                "deep": {"model": "claude-deep-test", "effort": "high"},
            }
        }
    },
}

if __package__:
    from ._llm_contract_support import LlmContract, CONFIGURATION
else:
    from _llm_contract_support import LlmContract, CONFIGURATION


class InferConfiguredContract(LlmContract):
    CAPACITY_REF = "/root/llm/infer.configured"

    async def configure_experiment(self):
        self.forwarded = []

        async def infer(_port, params):
            self.forwarded.append(params)
            return {"response": {"output": {"format": "text", "content": "ok"}}}

        self.engine.substitute("/root/llm/infer", infer)

    @covers(
        {"id": "morphing:8719ce4add97", "description": "Resolve the requested level and run a canonical inference through its provider."},
        {"id": "invariants:d21160fb5232", "description": "The LLM Wrapper inserts the configured model and effort into the request and delegates inference to the selected provider Capacity."},
    )
    async def test_resolves_model_and_effort_then_delegates(self):
        result = await self.call({"level": "deep", "request": {"messages": [{"role": "user", "content": "hello"}], "requirements": {}}})
        self.assertEqual(result["response"]["output"]["content"], "ok")
        forwarded = self.forwarded[0]
        self.assertEqual(forwarded["provider"], "anthropic")
        self.assertEqual((forwarded["request"]["model"], forwarded["request"]["requirements"]["reasoning"]), ("claude-deep-test", "high"))

    @covers({"id": "failure:0a4bb081e54e", "description": "Invalid selection or missing configuration reports a configuration error."})
    async def test_explicit_model_is_rejected_as_invalid_selection(self):
        response = await self.response({"request": {"model": "other", "requirements": {}}})
        self.assertEqual((response["status"], response["error"]["code"]), ("error", "configuration"))
