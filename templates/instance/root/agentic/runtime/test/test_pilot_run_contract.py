from pathlib import Path

from capacity_validation import covers, ConfiguredWrapperContract
from capacity_validation.fake_engine import FakeEngineError
import json

import importlib.util

_support_path = Path(__file__).resolve().parents[2] / "test" / "_pilot_protocol_support.py"
_spec = importlib.util.spec_from_file_location("_pilot_protocol_support", _support_path)
_support = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_support)
PilotProtocolContract = _support.PilotProtocolContract
journal_message = _support.journal_message


class PilotRunContract(PilotProtocolContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/runtime/pilot.run'

    @covers(
        {"id": "morphing:6552aeb4a142", "description": "An owned cognitive run becomes progressively advanced until no immediate cognitive work remains or execution must wait."},
        {"id": "invariants:1841ae7779c0", "description": "One current mailbox message is cognitively processed at a time."},
        {"id": "invariants:edd8a5b26996", "description": "Controls are applied only at safe points."},
    )
    async def test_drives_controls_then_normal_work_to_idle(self):
        lines = [journal_message(2, "control", "control", {"action": "set_intention", "intention": "updated"}), journal_message(3, "n1", "user", "first"), journal_message(4, "n2", "user", "second")]
        entries = [{"message_id": line["id"], "priority": "control" if line["kind"] == "control" else "normal", "status": "pending"} for line in lines]
        await self.prepare_run(lines=lines, entries=entries)
        self.outputs *= 2
        result = await self.protocol_call(recovered=False)
        self.assertEqual(result, {"status": "idle"})
        self.assertEqual(self.content("mailbox")["entries"], [])
        self.assertEqual([request["metadata"]["message_id"] for request in self.requests], ["n1", "n2"])
        self.assertEqual(json.loads(self.requests[0]["messages"][-1]["content"])["current_intention"], "updated")

    @covers(
        {"id": "invariants:3e4e50649988", "description": "Satisfied wait groups belong to the same logical run."},
    )
    async def test_satisfied_group_resumes_current_run(self):
        group = {"id": "g1", "condition": "all", "status": "satisfied", "expected": [{"type": "continuity", "ref": "other", "correlation": {"continuity_id": "other"}}], "received": [{"expected_ref": "other", "message_id": "answer", "outcome": "success"}]}
        lines = [journal_message(2, "current", "user", "first"), journal_message(3, "answer", "continuity", "answer")]
        entries = [{"message_id": "current", "priority": "normal", "status": "claimed", "claimed_by": "R1"}, {"message_id": "answer", "priority": "expected", "status": "claimed", "claimed_by": "R1"}]
        await self.prepare_run(lines=lines, entries=entries, current_message_id="current", active_wait_groups=[group])
        result = await self.protocol_call(recovered=False)
        self.assertEqual(result, {"status": "idle"})
        self.assertEqual(self.content("runtime")["active_wait_groups"], [])
        stimulus = json.loads(self.requests[0]["messages"][-1]["content"])["active_stimulus"]
        self.assertEqual(stimulus["kind"], "active_wait_result")

    @covers(
        {"id": "invariants:3155e992d0be", "description": "Only pilot.activate may enter this stage for its currently owned run."},
        {"id": "failure:534e2d78a27c", "description": "An invocation from outside pilot.activate or without the current run ownership is refused."},
    )
    async def test_protocol_and_run_preconditions(self):
        await self.prepare_run()
        await self.assert_protocol_refused()
