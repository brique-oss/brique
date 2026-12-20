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


class ControlDrainContract(PilotProtocolContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/runtime/control.drain'

    @covers(
        {"id": "morphing:323727d94726", "description": "Pending controls become applied and acknowledged state transitions before any new cognitive work begins."},
        {"id": "invariants:a20fa8f3c979", "description": "Controls never interrupt an inference, a capacity execution, or an individually atomic Matter mutation."},
        {"id": "invariants:9bd3ab9922b4", "description": "Controls are processed one at a time in message seq order."},
        {"id": "invariants:0bb98fa8e372", "description": "The cycle read, apply, acknowledge repeats while mailbox.read with priority control returns a control; the repetition is a responsibility of the Python wrapper, not a DSL operator."},
        {"id": "invariants:fb9887f3192b", "description": "Satisfied wait groups and normal work resume only after controls are exhausted."},
    )
    async def test_controls_are_processed_in_order_before_normal_work(self):
        lines = [journal_message(2, "c1", "control", {"action": "set_intention", "intention": "first"}),
                 journal_message(3, "c2", "control", {"action": "set_intention", "intention": "second"}), journal_message(4, "n", "user", "normal")]
        entries = [{"message_id": line["id"], "priority": "control" if line["kind"] == "control" else "normal", "status": "pending"} for line in lines]
        await self.prepare_run(lines=lines, entries=entries)
        self.assertEqual(await self.protocol_call(), {"status": "changed"})
        self.assertEqual(self.content("continuity")["current_intention"], "second")
        self.assertEqual([x["message_id"] for x in self.content("mailbox")["entries"]], ["n"])
        self.assertEqual(await self.protocol_call(), {"status": "none"})
        self.assertEqual(self.requests, [])

    @covers(
        {"id": "invariants:e745100c3485", "description": "After a delete control the run ends immediately: the mailbox is gone, so there is no acknowledgement and neither #work_cycle nor #settle continues."},
    )
    async def test_delete_terminates_without_acknowledgement(self):
        line = journal_message(2, "delete", "control", {"action": "delete", "cascade": True})
        await self.prepare_run(lines=[line], entries=[{"message_id": "delete", "priority": "control", "status": "pending"}])
        self.assertEqual(await self.protocol_call(), {"status": "deleted"})
        self.assertNotIn(("/root/agentic", "mailbox_c1"), self.engine.matters)
        self.assertNotIn(("/root/agentic", "runtime_c1"), self.engine.matters)

    @covers(
        {"id": "invariants:a1422135d54f", "description": "Only pilot.activate or its pilot.run stage may drain controls for its current run, at a safe point."},
        {"id": "failure:0db3f57ee264", "description": "A call from outside the pilot protocol or without the current run ownership is refused before claiming a control."},
    )
    async def test_protocol_and_run_preconditions(self):
        await self.prepare_run()
        await self.assert_protocol_refused()
