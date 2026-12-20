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


class MemoryEvocationPerceiveContract(PilotProtocolContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/memory/memory.evocation.perceive'

    @covers(
        {"id": "morphing:c308f069c5dc", "description": "The encounters of a pilot since its previous perception become a memory perception or an explicit absence or failure."},
        {"id": "invariants:68f8693c5f3e", "description": "Only structured encounters count (agentic_memory section 27): a Capacity targeted by a capacity_intention of the pilot (and its Context), a Matter named by matter.read or matter.read_batch, an element read by read.meaning, a Context explored by read.structure; never a result of meaning.query, never a reference written in free text."},
        {"id": "invariants:53e492aa2bec", "description": "A failed attempt is an encounter but never presented as a successful transformation."},
        {"id": "invariants:3601f1ad34ce", "description": "Intentions to memory.* capacities are not encounters: memory never evokes memory (section 36)."},
        {"id": "invariants:12ef8041df84", "description": "The encounters since the previous perception are perceived together, in one memory.perceive (section 32)."},
        {"id": "invariants:cd0f0d6787f4", "description": "Memories already present in the projected view (in a memory_evocation line, or returned by a memory.read of the pilot) are excluded before the budget; a memory that left the view may be evoked again at a new encounter (section 34)."},
        {"id": "invariants:a959540752f9", "description": "The section performs no LLM inference and changes no memory."},
        {"id": "invariants:4912f1921a76", "description": "Only the elements of the local instance are encounters: an intention or a Response of a remote instance is never captured, memorized or evoked; memory is local."},
    )
    async def test_structured_local_encounters_are_perceived_once(self):
        previous = {"ctx_id": "/root/shop", "element_kind": "document", "name": "already_known"}
        def intention(seq, target, params=None, **extra):
            return journal_message(seq, f"line{seq}", "capacity_intention", {"id": f"i{seq}", "target_capacity": target,
                "parameters": params or {}, "await_response": True, **extra})
        lines = [intention(2, "/root/shop/order.publish"), journal_message(3, "failure", "capacity_response", {"response": {"status": "error"}}),
                 intention(4, "/root/shop/matter.read", {"matter_id": "record"}), intention(5, "/root/shop/matter.read_batch", {"matter_ids": ["second"]}),
                 intention(6, "/root/shop/read.meaning", {"input": [{"element_kind": "capacity", "element_name": "other"}]}),
                 intention(7, "/root/explore/read.structure"), intention(8, "/root/meaning.query"),
                 intention(9, "/root/agentic/memory/memory.read", {"memories": [previous]}),
                 intention(10, "/root/remote/ignored", instance="@ext_peer"), journal_message(11, "text", "user", "/root/free/text" )]
        await self.prepare_run(lines=lines)
        self.pilot["memory"] = {"automatic_evocation": True}
        queries = []
        async def query(_port, params):
            queries.append(params)
            return {"result": [{"ctx_id": previous["ctx_id"], "element_type": "document", "name": previous["name"]}]}
        self.engine.substitute("/root/meaning.query", query)
        snapshot = self.engine.snapshot()
        result = await self.protocol_call()
        perceived = result["perceived"]
        names = {x["name"] for x in perceived["encounters"]}
        self.assertEqual(names, {"order.publish", "record", "second", "other"})
        self.assertEqual(set(perceived["contexts"]), {"/root/shop", "/root/explore"})
        self.assertEqual(perceived["memories"], [])
        self.assertTrue(queries)
        forwarded = [item for item in self.engine.observations if item.get("kind") == "wrapper_local_forward" and item.get("capacity_ref") == "/root/agentic/memory/memory.perceive"]
        self.assertEqual(len(forwarded), 1)
        self.assertEqual(perceived["through_seq"], len(self.journal()))
        self.assertEqual(self.engine.snapshot(), snapshot)
        self.assertEqual(self.requests, [])
        count = len(queries)
        self.pilot["memory"]["automatic_evocation"] = False
        self.assertIsNone((await self.protocol_call())["perceived"])
        self.assertEqual(len(queries), count)


    @covers(
        {"id": "invariants:69eb6563a78f", "description": "Only a run owned by pilot.activate may perform this stage."},
        {"id": "failure:534e2d78a27c", "description": "An invocation from outside pilot.activate or without the current run ownership is refused."},
    )
    async def test_protocol_and_run_preconditions(self):
        await self.prepare_run()
        await self.assert_protocol_refused()
