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


class DecisionApplyContract(PilotProtocolContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/decision/decision.apply'

    @covers(
        {"id": "morphing:15c597a4eb31", "description": "A validated cognitive decision becomes a sequence of explicit Brique effects."},
        {"id": "invariants:e8a290960c62", "description": "Application order is intention_update, projection_request, wait_group, intentions, messages: a wait group is materialized before the awaited intentions it references are invoked."},
    )
    async def test_update_wait_and_intention_are_applied_in_order(self):
        await self.prepare_run()
        called = []
        async def tool(_port, params):
            called.append((params, self.content("continuity")["current_intention"], list(self.content("runtime")["active_wait_groups"])))
            return {}
        self.engine.substitute("/root/tools/run", tool)
        output = {"intention_update": "new goal", "wait_group": {"id": "g1", "status": "waiting", "condition": "all", "expected": [{"type": "intention", "ref": "i1", "correlation": {"intention_id": "i1"}}], "received": []},
                  "intentions": [{"id": "i1", "target_capacity": "/root/tools/run", "parameters": {}, "await_response": True}], "messages": []}
        result = await self.protocol_call(output=output, refusals=0, absorbed=[])
        self.assertEqual(result["state"], "waiting")
        await self.engine.drain()
        self.assertEqual(called[0][1], "new goal")
        self.assertEqual(called[0][2][0]["id"], "g1")
        kinds = [line.get("content", {}).get("event") for line in self.journal() if isinstance(line.get("content"), dict)]
        self.assertLess(kinds.index("intention_update"), kinds.index("wait_group_created"))

    @covers(
        {"id": "invariants:5aad3ea03c08", "description": "Successful earlier effects remain real when a later effect fails."},
    )
    async def test_failure_retains_earlier_effects_and_skips_remaining(self):
        await self.prepare_run()
        output = {"intention_update": "persisted", "intentions": [{"id": "own", "target_capacity": "/root/agentic/runtime/pilot.activate", "parameters": {"continuity_id": "c1"}, "await_response": True}], "messages": [{"to": "user:1", "kind": "user", "content": "not sent"}]}
        result = await self.protocol_call(output=output, refusals=0, absorbed=[])
        self.assertEqual(result["state"], "again")
        self.assertEqual(self.content("continuity")["current_intention"], "persisted")
        self.assertEqual(result["stimulus"]["remaining"], ["message:0"])

    @covers(
        {"id": "invariants:3a879ac50bfd", "description": "The decision belongs to the current run of pilot.activate and is applied using the pilot policy of that run."},
        {"id": "failure:c082347ef7c2", "description": "An invocation from outside the active pilot protocol or without run ownership is refused before effects."},
    )
    async def test_protocol_and_run_preconditions(self):
        await self.prepare_run()
        await self.assert_protocol_refused()
