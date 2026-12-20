from pathlib import Path

from capacity_validation import covers, ConfiguredWrapperContract
from capacity_validation.fake_engine import FakeEngineError
import asyncio

import importlib.util

_support_path = Path(__file__).resolve().parents[2] / "test" / "_pilot_protocol_support.py"
_spec = importlib.util.spec_from_file_location("_pilot_protocol_support", _support_path)
_support = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_support)
PilotProtocolContract = _support.PilotProtocolContract
journal_message = _support.journal_message


class VocabularyCollectContract(PilotProtocolContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/cognition/vocabulary.collect'

    @covers(
        {"id": "morphing:3cf7e53702ca", "description": "The qualifications of the resources of the world become one stable snapshot of the cognitive possibilities a pilot may discover."},
        {"id": "invariants:5bb1151b499e", "description": "No LLM inference, no interpretation or synthesis: the vocabulary is what vocabulary.query returns, merged deterministically over the instances (the same answers give the same text)."},
        {"id": "invariants:bc7f1eae1610", "description": "vocabulary.query is a global projection: a path it shows does not grant access to the resources qualified by it; discovery and mobilization stay under the existing rights."},
        {"id": "invariants:5beb946850f6", "description": "Requirements are qualified under objective.requirement.meaning: a cognitive Requirement never enters this vocabulary."},
        {"id": "invariants:656a7ff7701c", "description": "Without remote_instances the collection, its result and the section of the system text are exactly as before: one local query, no connected or not_connected line."},
    )
    async def test_local_query_returns_exact_cognitive_vocabulary(self):
        await self.prepare_run()
        queries = []
        expected = {"reasoning": {"method": ["deduction"]}}
        async def local(_port, params):
            queries.append(params)
            return {"vocabulary": expected}
        self.engine.substitute("/root/vocabulary.query", local)
        before = self.engine.snapshot()
        result = await self.protocol_call()
        self.assertEqual(result["vocabulary"], expected)
        self.assertIsNone(result["instances"])
        self.assertEqual(queries, [{"axis": "objective", "path": "cognition"}])
        self.assertEqual(self.engine.snapshot(), before)
        self.assertEqual(self.requests, [])

    @covers(
        {"id": "invariants:a68039f3f716", "description": "not_found (path_not_found, which reaches a wrapper without its reason) is an empty vocabulary, not an error; any other failure leaves it unknown, recorded as an event cognitive_vocabulary_unavailable with its reason and message, and the activity goes on."},
    )
    async def test_absence_and_unavailable_are_distinguished(self):
        await self.prepare_run()
        async def absent(_port, _params):
            raise FakeEngineError("not_found", "missing")
        self.engine.substitute("/root/vocabulary.query", absent)
        self.assertEqual((await self.protocol_call())["vocabulary"], {})
        async def denied(_port, _params):
            raise FakeEngineError("refused", "not permitted", {"reason": "unauthorized"})
        self.engine.substitute("/root/vocabulary.query", denied)
        result = await self.protocol_call()
        self.assertIsNone(result["vocabulary"])
        self.assertIsNotNone(result["unavailable"])
        self.assertEqual(self.journal()[-1]["content"]["event"], "cognitive_vocabulary_unavailable")

    @covers(
        {"id": "invariants:e67cadda0fde", "description": "With remote_instances (/root/agentic/pilot/document/remote_instances), the remote queries go out at the same time as the local one; each remote instance is waited for at most limits.remote_discovery_timeout_s (default 5), so a stopped instance delays the activation by that bound at most, never more."},
        {"id": "invariants:45e85c487f0c", "description": "A remote instance that does not answer in time, or answers an error, is not_connected with its reason, and the vocabulary of the others is kept; a failure of the local instance is recorded the same way. Only when no instance answered is the vocabulary unknown (event cognitive_vocabulary_unavailable)."},
    )
    async def test_concurrent_remote_collection_and_partial_failure(self):
        await self.prepare_run()
        self.pilot["remote_instances"] = [{"address": "@ext_peer"}, {"address": "@ext_down"}]
        self.pilot["limits"] = {"remote_discovery_timeout_s": 1}
        entered = asyncio.Event()
        async def local(_port, _params):
            await asyncio.wait_for(entered.wait(), 0.8)
            return {"vocabulary": {"method": ["a"]}}
        async def peer(_port, _params):
            entered.set()
            return {"vocabulary": {"method": ["b", "a"]}}
        async def down(_port, _params):
            await asyncio.sleep(2)
            return {"vocabulary": {"ignored": ["late"]}}
        self.engine.substitute("/root/vocabulary.query", local)
        self.engine.substitute("@ext_peer:/root/vocabulary.query", peer)
        self.engine.substitute("@ext_down:/root/vocabulary.query", down)
        started = asyncio.get_running_loop().time()
        result = await self.protocol_call()
        self.assertLess(asyncio.get_running_loop().time() - started, 1.8)
        self.assertEqual(result["vocabulary"], {"method": ["a", "b"]})
        self.assertEqual(result["instances"]["connected"], ["local", "@ext_peer"])
        self.assertIn("@ext_down", result["instances"]["not_connected"])

    @covers(
        {"id": "invariants:fc6a68ea6b47", "description": "Only pilot.activate may collect the vocabulary for its currently owned run."},
        {"id": "failure:534e2d78a27c", "description": "An invocation from outside pilot.activate or without the current run ownership is refused."},
    )
    async def test_protocol_and_run_preconditions(self):
        await self.prepare_run()
        await self.assert_protocol_refused()
