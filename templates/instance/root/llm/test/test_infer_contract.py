from __future__ import annotations

import copy
import json
import unittest
from pathlib import Path

from capacity_validation import RealEngine, covers
from capacity_validation.inference_experiment import local_inference

INSTANCE_ROOT = Path(__file__).resolve().parents[2]


class InferDslContract(unittest.IsolatedAsyncioTestCase):
    CAPACITY_REF = "/root/llm/infer"
    FIXTURE_CONTEXT = "/root/atelier/validation_agentic/scenarios"

    @staticmethod
    def request():
        return {
            "provider": "fake",
            "model": "scripted",
            "messages": [
                {"role": "system", "content": "contract test"},
                {"role": "user", "content": json.dumps({
                    "continuity_id": "validation", "current_intention": "verify routing",
                    "current_message": {"id": "m1", "kind": "user", "from": "user:1", "content": "hello"},
                })},
            ],
            "requirements": {},
            "parameters": {},
        }

    async def restore(self, engine: RealEngine, matter_id: str, content):
        current = await engine.matter_read(matter_id, self.FIXTURE_CONTEXT)
        await engine.matter_write(
            matter_id, content=content, expected_revision=current.revision, context=self.FIXTURE_CONTEXT,
        )

    @covers(
        {"id": "morphing:8dec4fe79877", "description": "An inference request with an explicit or configured model selection becomes the canonical response of the resolved provider and model."},
        {"id": "invariants:d953e2869a7e", "description": "An explicit provider and model take the existing direct route. The router forwards that request as an opaque transit value."},
        {"id": "invariants:46a266426e5c", "description": "Inference requests and responses are transit values. Level resolution uses the configuration already loaded in the Wrapper."},
        {"id": "success:2f1f5e04ced1", "description": "The inference Capacity returns a canonical response with the actual provider and model in response.resolved."},
    )
    async def test_explicit_fake_provider_receives_the_canonical_request_unchanged(self):
        engine = RealEngine()
        log_before = await engine.matter_read("llm_calls", self.FIXTURE_CONTEXT)
        original_log = copy.deepcopy(log_before.content)
        script_before = await engine.matter_read("llm_script", self.FIXTURE_CONTEXT)
        original_script = copy.deepcopy(script_before.content)
        request = self.request()
        try:
            await self.restore(engine, "llm_script", {"rules": [{
                "when": {"continuity": "validation", "message_id": "m1"},
                "then": {"output": {"messages": [{
                    "to": "user:1", "kind": "user", "content": "ok {{mid}}",
                }]}},
            }]})
            result = await engine.call_capacity(self.CAPACITY_REF, {"provider": "fake", "request": request})

            response = result["response"]
            self.assertEqual(response["resolved"], {"provider": "fake", "model": "scripted"})
            self.assertEqual(response["output"]["content"]["messages"][0]["content"], "ok m1")
            logged = await engine.matter_read("llm_calls", self.FIXTURE_CONTEXT)
            last = logged.content["calls"][-1]
            self.assertEqual((last["continuity"], last["message_id"], last["provider"]), ("validation", "m1", "fake"))
            self.assertEqual(last["current_intention"], "verify routing")
        finally:
            try:
                await self.restore(engine, "llm_script", original_script)
            finally:
                await self.restore(engine, "llm_calls", original_log)

    @covers(
        {"id": "failure:c37758ab4df1", "description": "An unsupported level, unavailable configuration or missing provider and level mapping yields a configuration error. A missing mapping identifies the requested provider and level."},
    )
    async def test_unsupported_configured_level_is_a_configuration_error(self):
        engine = RealEngine()
        request = self.request()
        request.pop("provider")
        request.pop("model")
        answer = await engine.call_capacity_response(self.CAPACITY_REF, {"level": "impossible", "request": request})
        self.assertEqual(answer["status"], "error")
        self.assertEqual(answer["error"]["code"], "configuration")

    @covers(
        {"id": "failure:85502b7d2938", "description": "The SDK or selected provider returns an inference error."},
    )
    async def test_selected_provider_error_is_propagated(self):
        engine = RealEngine()
        script_before = await engine.matter_read("llm_script", self.FIXTURE_CONTEXT)
        log_before = await engine.matter_read("llm_calls", self.FIXTURE_CONTEXT)
        original_script = copy.deepcopy(script_before.content)
        original_log = copy.deepcopy(log_before.content)
        scripted_error = {"rules": [{"when": {}, "then": {"error": "controlled provider failure"}}]}
        await engine.matter_write(
            "llm_script", content=scripted_error,
            expected_revision=script_before.revision, context=self.FIXTURE_CONTEXT,
        )
        try:
            answer = await engine.call_capacity_response(
                self.CAPACITY_REF, {"provider": "fake", "request": self.request()},
            )
            self.assertEqual(answer["status"], "error")
            self.assertIn("controlled provider failure", answer["error"]["message"])
            logged = await engine.matter_read("llm_calls", self.FIXTURE_CONTEXT)
            self.assertEqual(len(logged.content["calls"]), len(original_log.get("calls", [])) + 1)
        finally:
            await self.restore(engine, "llm_script", original_script)
            await self.restore(engine, "llm_calls", original_log)

    @covers(
        {"id": "invariants:32e89faf4af2", "description": "Configured selection resolves the chosen level on the chosen provider. The instance default supplies the provider when omitted. An entirely unqualified request uses both instance defaults."},
        {"id": "invariants:3bfaa31db9cc", "description": "Configured selection supplies the concrete provider, model and optional configured provider effort to the canonical request. The inference content stays intact."},
        {"id": "invariants:0ddfde63bec6", "description": "All real providers use the same inference Capacity. The SDK adapts the canonical options for the resolved model on the configured connection."},
    )
    async def test_configured_routes_use_the_same_nominal_inference_and_adapt_options(self):
        engine = RealEngine()
        request = {"messages": [{"role": "user", "content": "preserve this inference content exactly"}],
                   "parameters": {"max_output_tokens": 77}, "requirements": {}, "output": {"format": "text"}}
        async with local_inference(engine, INSTANCE_ROOT) as model:
            model.outputs = ["default", "standard", "deep", "direct"]
            cases = [
                ({}, "contract-anthropic", "claude-haiku-contract", "/anthropic/messages"),
                ({"level": "standard"}, "contract-anthropic", "claude-sonnet-contract", "/anthropic/messages"),
                ({"provider": "contract-chat", "level": "deep"}, "contract-chat", "gpt-5-mini", "/chat/chat/completions"),
                ({"provider": "contract-chat"}, "contract-chat", "gpt-4o-mini", "/chat/chat/completions"),
            ]
            for index, (selection, provider, name, path) in enumerate(cases):
                canonical = copy.deepcopy(request)
                if index == 3:
                    canonical.update(provider=provider, model=name)
                result = await engine.call_capacity_response(self.CAPACITY_REF, {**selection, "request": canonical})
                self.assertEqual(result["status"], "ok", (index, result, model.requests, model.errors))
                response = result["payload"]["response"]
                self.assertEqual(response["resolved"], {"provider": provider, "model": name})
                self.assertEqual(response["output"]["content"], ["default", "standard", "deep", "direct"][index])
                sent = model.requests[index]
                self.assertEqual((sent["method"], sent["path"], sent["body"]["model"]), ("POST", path, name))
                self.assertIn(request["messages"][0]["content"], json.dumps(sent["body"]["messages"]))
                self.assertEqual(sent["body"].get("max_tokens", sent["body"].get("max_completion_tokens")), 77)
                if index == 2:
                    self.assertEqual(sent["body"]["reasoning_effort"], "high")
            self.assertEqual(len(model.requests), 4)
            self.assertEqual(model.errors, [])

    @covers({"id": "failure:3ad7bfadc0a6", "description": "Configured selection refuses an explicit model, a provider without a level or a provider constraint conflicting with the selected provider."})
    async def test_conflicting_model_selections_are_refused_before_provider_call(self):
        engine = RealEngine()
        async with local_inference(engine, INSTANCE_ROOT) as model:
            for selection, request in [
                ({"level": "fast"}, {"model": "explicit"}),
                ({"provider": "contract-anthropic"}, {}),
                ({"level": "fast"}, {"requirements": {"provider": "contract-chat"}}),
                ({"provider": "contract-chat", "level": "deep"}, {"provider": "contract-anthropic"}),
            ]:
                with self.subTest(selection=selection, request=request):
                    response = await engine.call_capacity_response(self.CAPACITY_REF, {**selection, "request": request})
                    self.assertEqual((response["status"], response["error"]["code"]), ("error", "configuration"))
                    self.assertEqual(response["error"]["details"]["reason"], "invalid_model_selection")
            self.assertEqual(model.requests, [])


if __name__ == "__main__":
    unittest.main()
