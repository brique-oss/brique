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


class MemoryEvocationRecordContract(PilotProtocolContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/memory/memory.evocation.record'

    @covers(
        {"id": "morphing:e48c72187f5a", "description": "A perception becomes its trace in the journal: a perception lived by the pilot, or the point reached."},
        {"id": "invariants:9660dc5562d2", "description": "The line is written only when at least one memory is evoked; it carries through_seq, the last journal line taken into account. When nothing is evoked, an event memory_perceived records through_seq outside the thread of the model."},
        {"id": "invariants:0bb356bbb275", "description": "through_seq never goes past a line whose encounters were not perceived: a perception interrupted or failed leaves its encounters for the next one; a reproduced evocation is preferred to a lost one, and the exclusion of the memories present in the view limits it (section 35)."},
        {"id": "invariants:14da153e3250", "description": "A perception that fails is recorded as an event memory_perception_failed and the inference goes on without evocation; it is attempted at most once per inference (section 37)."},
    )
    async def test_success_empty_and_failure_have_distinct_journal_outcomes(self):
        await self.prepare_run()
        memory = {"memory": {"ctx_id": "/root/shop", "element_kind": "document", "name": "lesson"}, "evocation": "Past experience"}
        await self.protocol_call(perceived={"memories": [memory], "through_seq": 1, "encounters": [], "contexts": [], "truncated": False})
        evoked = self.journal()[-1]
        self.assertEqual(evoked["kind"], "memory_evocation")
        self.assertEqual(evoked["content"]["through_seq"], 1)
        self.assertEqual(evoked["content"]["memories"], [memory])
        await self.protocol_call(perceived={"memories": [], "through_seq": 2})
        self.assertEqual(self.journal()[-1]["content"], {"event": "memory_perceived", "through_seq": 2})
        await self.protocol_call(perceived={"failed": "unavailable", "message": "no answer"})
        self.assertEqual(self.journal()[-1]["content"], {"event": "memory_perception_failed", "reason": "unavailable", "message": "no answer"})
        length = len(self.journal())
        await self.protocol_call(perceived=None)
        self.assertEqual(len(self.journal()), length)
        self.assertEqual(len([line for line in self.journal() if line["kind"] == "memory_evocation"]), 1)

    @covers(
        {"id": "invariants:1d73dbbed0e0", "description": "Only a run owned by pilot.activate may record its perception."},
        {"id": "failure:534e2d78a27c", "description": "An invocation from outside pilot.activate or without the current run ownership is refused."},
    )
    async def test_protocol_and_run_preconditions(self):
        await self.prepare_run()
        await self.assert_protocol_refused()
