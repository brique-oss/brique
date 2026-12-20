"""Experimental state and callers shared by the contracts of the pilot protocol."""
from __future__ import annotations

import copy
import importlib.util
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract
from capacity_validation.fake_engine import FakeEngineError
_support_path = Path(__file__).with_name("_agentic_contract_support.py")
_spec = importlib.util.spec_from_file_location("_agentic_contract_support", _support_path)
_support = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_support)
configure_experiment = _support.configure_experiment
journal_message = _support.journal_message


class PilotProtocolContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[2]
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        await configure_experiment(self)
        self.pilot = {"id": "pilot_default", "prompt": "Act explicitly.", "model": {"provider": "contract", "model": "deterministic"},
                      "parameters": {}, "default_projection": {}, "known_capacities": [], "rules": []}
        self.engine.matters[("/root/agentic", "pilot_default")]["content"] = self.pilot
        self.requests = []
        self.outputs = [{"messages": [{"to": "user:1", "kind": "user", "content": "done"}]}]

    def substitute_dependencies(self):
        async def infer(_port, params):
            self.requests.append(copy.deepcopy(params["request"]))
            output = self.outputs.pop(0)
            if isinstance(output, dict) and "response" in output:
                return output
            return {"response": {"output": {"format": "json", "content": output}, "usage": {"input_tokens": 33}}}

        self.engine.substitute("/root/llm/infer", infer)
        async def vocabulary(_port, _params):
            return {"vocabulary": {}}
        self.engine.substitute("/root/vocabulary.query", vocabulary)
        async def wake(_port, _params):
            return {}
        self.engine.substitute("/root/agentic/runtime/pilot.activate", wake)

    async def prepare_run(self, lines=(), entries=(), **runtime):
        self.substitute_dependencies()
        await self.wrapper.call("/root/agentic/continuity/continuity.create", {
            "continuity_id": "c1", "initial_intention": "goal",
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
        })
        self.journal().extend(lines)
        self.content("mailbox")["entries"].extend(entries)
        self.content("runtime").update(status="running", run_id="R1", **runtime)
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        self.substitute_dependencies()

    def journal(self):
        return self.engine.matters[("/root/agentic", "journal_c1")]["lines"]

    def content(self, kind):
        return self.engine.matters[("/root/agentic", f"{kind}_c1")]["content"]

    def params(self, **overrides):
        params = {"continuity_id": "c1", "run_id": "R1", "pilot": self.pilot, "capacity_ref": None,
                  "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"}, "lineage_id": "c1"}
        params.update(overrides)
        return params

    async def protocol_call(self, **overrides):
        return await self.wrapper.call(self.CAPACITY_REF, self.params(**overrides),
                                       caller_context="/root/agentic/runtime", caller_capacity="pilot.activate")

    async def assert_protocol_refused(self):
        before = self.engine.snapshot()
        result = await self.response(self.params())
        self.assertEqual((result["status"], result["error"]["code"]), ("error", "refused"))
        with self.assertRaises(FakeEngineError) as error:
            await self.protocol_call(run_id="wrong")
        self.assertEqual(error.exception.code, "refused")
        self.assertEqual(self.engine.snapshot(), before)
