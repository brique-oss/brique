from __future__ import annotations

import asyncio
import copy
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


class InferResolveContract(LlmContract):
    CAPACITY_REF = "/root/llm/infer.resolve"

    @covers(
        {"id": "morphing:0a0c559bf3a3", "description": "Resolve the configured provider and model before a caller shapes a provider-dependent request."},
        {"id": "invariants:dc0ecf3706d1", "description": "This internal operation reads the same startup snapshot as infer.configured. It performs no inference."},
    )
    async def test_resolves_startup_snapshot_without_inference(self):
        result = await self.call({"provider": "anthropic", "level": "deep"})
        self.assertEqual((result["provider"], result["model"], result["effort"], result["level"]), ("anthropic", "claude-deep-test", "high", "deep"))
        calls = [item for item in self.engine.observations if item["kind"] == "capacity_call"]
        self.assertEqual([item["capacity_ref"] for item in calls], [self.CAPACITY_REF])

    @covers({"id": "failure:0a4bb081e54e", "description": "Invalid selection or missing configuration reports a configuration error."})
    async def test_invalid_level_is_configuration_error(self):
        response = await self.response({"provider": "anthropic", "level": "impossible"})
        self.assertEqual((response["status"], response["error"]["code"]), ("error", "configuration"))

    @covers({"id": "morphing:0a0c559bf3a3", "description": "Resolve the configured provider and model before a caller shapes a provider-dependent request."})
    async def test_default_and_explicit_model_selection(self):
        for params, level, model in (({}, "fast", "claude-haiku-test"),
                                     ({"provider": None, "level": None}, "fast", "claude-haiku-test"),
                                     ({"level": "deep"}, "deep", "claude-deep-test")):
            with self.subTest(params=params):
                route = await self.call(params)
                self.assertEqual((route["provider"], route["level"], route["model"]), ("anthropic", level, model))

    @covers({"id": "failure:0a4bb081e54e", "description": "Invalid selection or missing configuration reports a configuration error."})
    async def test_invalid_selections_are_configuration_errors(self):
        for params in ({"provider": "unknown"}, {"provider": " anthropic"}, {"level": "standard"}, {"level": 1}):
            with self.subTest(params=params):
                response = await self.response(params)
                self.assertEqual((response["status"], response["error"]["code"]), ("error", "configuration"))


class InferResolveMissingConfigurationContract(LlmContract):
    CAPACITY_REF = "/root/llm/infer.resolve"
    MATTERS = {"model_configuration": {}}

    @covers({"id": "failure:0a4bb081e54e", "description": "Invalid selection or missing configuration reports a configuration error."})
    async def test_empty_configuration_is_configuration_error(self):
        response = await self.response({})
        self.assertEqual((response["status"], response["error"]["code"]), ("error", "configuration"))


class InferResolveInvalidConfigurationContract(LlmContract):
    CAPACITY_REF = "/root/llm/infer.resolve"

    @covers({"id": "failure:0a4bb081e54e", "description": "Invalid selection or missing configuration reports a configuration error."})
    async def test_invalid_startup_configurations_are_refused(self):
        cases = [
            {"default_provider": " anthropic"},
            {"default_level": "standard"},
            {"unknown": True},
            {"providers": {"anthropic": {"levels": []}}},
            {"providers": {"anthropic": {"levels": {"fast": {"model": " model"}}}}},
            {"providers": {"anthropic": {"levels": {"fast": {"model": "model", "unknown": True}}}}},
            {"providers": {"anthropic": {"levels": {"fast": {"model": "model"}},
                                         "connection": {"protocol": "invalid", "base_url": "https://example.test", "authentication": "none"}}}},
        ]
        for changes in cases:
            with self.subTest(changes=changes):
                configuration = copy.deepcopy(CONFIGURATION)
                configuration.update(changes)
                await self.engine.stop_wrapper(self.wrapper)
                view = await self.port.matter_read("model_configuration", context="/root/llm")
                await self.port.matter_write("model_configuration", content=configuration, expected_revision=view.revision, context="/root/llm")
                self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
                response = await self.response({})
                self.assertEqual((response["status"], response["error"]["code"]), ("error", "configuration"))
