from pathlib import Path
from capacity_validation import covers
import importlib.util

_support_path = Path(__file__).resolve().parents[2] / "test" / "_pilot_protocol_support.py"
_spec = importlib.util.spec_from_file_location("_pilot_protocol_support", _support_path)
_support = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_support)
PilotProtocolContract = _support.PilotProtocolContract
journal_message = _support.journal_message


class PilotStepContract(PilotProtocolContract):
    CAPACITY_REF = "/root/agentic/runtime/pilot.step"

    @covers(
        {"id": "morphing:68d6a1c6a9fe", "description": "The current owned message becomes one observed cognitive step and an explicit continuation or completion."},
        {"id": "invariants:534b424c7370", "description": "The LLM receives explicit direction and projected context."},
        {"id": "invariants:899b7fdc55ed", "description": "No requested effect occurs before validation."},
        {"id": "invariants:37699e8e39ec", "description": "At most one correction inference follows an invalid output."},
        {"id": "invariants:6292c7a37cdd", "description": "The inference window covers reading the projection and recording the decision, and the decision effects occur after that window."},
    )
    async def test_step_records_decision_before_applying_and_leaves_completion_to_run(self):
        line = journal_message(2, "current", "user", "hello")
        await self.prepare_run(lines=[line], entries=[{"message_id": "current", "priority": "normal", "status": "claimed", "claimed_by": "R1"}], current_message_id="current")
        self.outputs = [{}, {"messages": [{"to": "user:1", "kind": "user", "content": "corrected"}]}]
        result = await self.protocol_call(message_id="current", absorbed_now=[])
        self.assertEqual(result["state"], "complete")
        self.assertEqual(len(self.requests), 2)
        self.assertEqual(self.requests[0]["metadata"]["current_message"], line)
        completion = next(x for x in self.journal() if x["kind"] == "completion")
        output = next(x for x in self.journal() if x["kind"] == "pilot")
        self.assertLess(completion["seq"], output["seq"])
        self.assertEqual(output["content"]["content"], "corrected")
        self.assertEqual(self.content("mailbox")["entries"][0]["status"], "claimed")
        self.assertEqual(self.content("runtime")["run_id"], "R1")

    @covers(
        {"id": "invariants:6a038385ef67", "description": "Only the current pilot protocol may perform a cognitive step."},
        {"id": "failure:9a7e5679b582", "description": "An invocation from outside the active pilot protocol or without run ownership is refused."},
    )
    async def test_protocol_and_run_preconditions(self):
        await self.prepare_run()
        await self.assert_protocol_refused()
