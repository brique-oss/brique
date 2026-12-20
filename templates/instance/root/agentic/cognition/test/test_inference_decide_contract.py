from pathlib import Path

from capacity_validation import covers, ConfiguredWrapperContract
from capacity_validation.fake_engine import FakeEngineError

import importlib.util

_support_path = Path(__file__).resolve().parents[2] / "test" / "_pilot_protocol_support.py"
_spec = importlib.util.spec_from_file_location("_pilot_protocol_support", _support_path)
_support = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_support)
PilotProtocolContract = _support.PilotProtocolContract
journal_message = _support.journal_message


class InferenceDecideContract(PilotProtocolContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/cognition/inference.decide'

    @covers(
        {"id": "morphing:a9482a44bf5b", "description": "A canonical cognitive request becomes one validated executable decision, a native tool turn or an explicit failure."},
        {"id": "invariants:91381032a0f2", "description": "Only one correction inference is allowed."},
        {"id": "invariants:9a22ec38df9e", "description": "Mechanical repairs are traced before validation; the result of decision.validate is the decision available for application."},
        {"id": "invariants:0b4936ed3c7a", "description": "An execution-failure stimulus is processed by the same inference and validation transformation."},
    )
    async def test_correction_is_bounded_and_uses_same_provider_route(self):
        await self.prepare_run()
        request = {"provider": "contract", "model": "deterministic", "messages": [{"role": "user", "content": '{"active_stimulus":{"kind":"execution_result"}}'}]}
        self.outputs = [{}, {"messages": [{"to": "user:1", "kind": "user", "content": "corrected"}]}]
        result = await self.protocol_call(request=request, used_intention_ids=[])
        self.assertEqual(result["output"]["messages"][0]["content"], "corrected")
        self.assertEqual(result["measured_tokens"], 33)
        self.assertEqual(len(self.requests), 2)
        self.assertEqual(self.requests[1]["provider"], self.requests[0]["provider"])
        self.assertIn("validation_error", self.requests[1]["messages"][-1]["content"])
        self.assertTrue(any(line.get("content", {}).get("event") == "validation_error" for line in self.journal() if isinstance(line.get("content"), dict)))

    @covers(
        {"id": "failure:ff3994666541", "description": "A second invalid decision fails explicitly after the single correction."},
    )
    async def test_second_invalid_output_is_refused_after_one_correction(self):
        await self.prepare_run()
        self.outputs = [{}, {}]
        with self.assertRaises(FakeEngineError) as error:
            await self.protocol_call(request={"provider": "contract", "messages": []}, used_intention_ids=[])
        self.assertEqual(error.exception.code, "invalid")
        self.assertEqual(len(self.requests), 2)

    @covers(
        {"id": "invariants:4cc032bbf8bd", "description": "Only the current pilot run may infer a decision from its canonical request."},
        {"id": "failure:caf9cfb0cd59", "description": "An invocation from outside pilot.activate or without the current run ownership is refused before inference."},
    )
    async def test_protocol_and_run_preconditions(self):
        await self.prepare_run()
        await self.assert_protocol_refused()
