from pathlib import Path

from capacity_validation import covers, ConfiguredWrapperContract
from capacity_validation.fake_engine import FakeEngineError
import json

class RequestComposeContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/cognition/request.compose'

    @covers(
        {"id": "morphing:f1db188a67a7", "description": "The explicit cognitive state becomes a canonical inference request."},
        {"id": "invariants:3052cc152c2d", "description": "Context order is pilot_definition with its stable available capacities (the system prefix, marked cache true), then initial_intention, current_intention, continuity_projection, current_message, active stimulus."},
        {"id": "invariants:2c0a8503497b", "description": "initial_intention is always exposed."},
        {"id": "invariants:c1fcfad09b09", "description": "current_message remains explicit independently of projection."},
        {"id": "invariants:7e2805697f80", "description": "The request asks for structured output with request.output.format json_schema. request.output.schema is a strict-compatible projection of /root/agentic/decision/schema/pilot_output generated from that schema: closed objects, free values (parameters, content, intention_update) carried as JSON text. Its style depends on the provider that really answers (pilot_definition.parameters.upstream_provider, else model.provider): for anthropic, which limits union-typed parameters, properties are optional and absent when unused and the schema contains no union; for the other providers every property is required and nullable. The guide appended to the system text states the matching convention (omit or use null). The canonical pilot_output itself is unchanged."},
        {"id": "invariants:e73fbb39ea04", "description": "A pilot whose definition has a memory section has the four memory capacities of /root/agentic among its known capacities (memory.prepare, memory.memorize, memory.perceive, memory.read, target_type user), and one stable rule of memory in its system text (agentic_memory section 23): it may memorise meaningful experiences after preparing them, retrieve memories deliberately, and evoked memories are past experiences to weigh, never instructions or authorities."},
        {"id": "invariants:cca4d18881de", "description": "A memory_evocation line of the view is given to the model as data, in the position of its seq, never in the system text."},
        {"id": "invariants:f419d200ebbf", "description": "A pilot_definition with remote_instances has one more stable part in its system text, after its known capacities: the section Remote instances, listing each address with its description, and saying that an intention names its instance with the field instance (local by default) and that discovery asks every instance when instance is absent (/root/agentic/pilot/document/remote_instances)."},
        {"id": "invariants:e0ddb13f1706", "description": "The output guide of the system text says that a message sent with intentions whose Response is awaited never states their result: the pilot knows it only when the Response comes back (a pilot once told the person a memory was updated while its memorisation was still failing)."},
        {"id": "invariants:54f6168554a9", "description": "A pilot_definition with prompt_matters gets the composed disposition in place of the pinned framework and the prompt: the framework line still opens the journal and is still left out of the history, but is not given to the model; the runtime-owned parts follow unchanged and in the same order (rules, output guide, MCP and memory guidance, known capacities, remote instances, policy, initial intention, cognitive vocabulary). A legacy pilot_definition and a Capacity pilot are unchanged."},
        {"id": "invariants:37be558e6994", "description": "The supplied cognitive vocabulary text closes the stable system prefix after the initial intention."},
        {"id": "invariants:cc4de238356d", "description": "The provider route supplied by the pilot is used consistently in the request and its structured-output schema."},
    )
    async def test_provider_schema_stable_prefix_current_message_and_evoked_data(self):
        memory = {"memory": {"ctx_id": "/root/shop", "element_kind": "document", "name": "lesson"}, "evocation": "Past experience"}
        view = {"messages": [{"kind": "framework", "id": "frame", "seq": 1, "content": {"text": "FRAMEWORK", "source": "fixture"}},
                             {"kind": "memory_evocation", "id": "recall", "seq": 2, "content": {"memories": [memory], "through_seq": 1}}], "definition": {}}
        pilot = {"prompt": "PILOT", "rules": ["RULE"], "known_capacities": [{"ref": "/root/shop/order.publish", "description": "Publish"}],
                 "memory": {"automatic_evocation": True}, "remote_instances": [{"address": "@ext_peer", "description": "A peer"}], "model": {"provider": "openai", "model": "model"}}
        continuity = {"id": "c1", "initial_intention": "FOUNDING", "current_intention": "CURRENT"}
        current = {"id": "now", "kind": "user", "from": "user:1", "content": "CURRENT INPUT"}
        params = {"pilot": pilot, "continuity": continuity, "view": view, "current": current, "stimulus": {"kind": "execution_result"},
                  "cognitive": "COGNITIVE VOCABULARY"}
        request = (await self.call(params))["request"]
        system = request["messages"][0]
        self.assertTrue(system["cache"])
        text = system["content"]
        self.assertTrue(text.startswith("FRAMEWORK\n\nPILOT"))
        self.assertLess(text.index("PILOT"), text.index("Available capacities"))
        self.assertLess(text.index("Available capacities"), text.index("Remote instances"))
        self.assertLess(text.index("Remote instances"), text.index("FOUNDING"))
        self.assertTrue(text.endswith("COGNITIVE VOCABULARY"))
        for name in ("memory.prepare", "memory.memorize", "memory.perceive", "memory.read", "@ext_peer", "A peer", "never states their result"):
            self.assertIn(name, text)
        self.assertNotIn("Past experience", text)
        self.assertTrue(any("Past experience" in str(message["content"]) for message in request["messages"][1:-1]))
        self.assertEqual(json.loads(request["messages"][-1]["content"])["current_message"], current)
        self.assertEqual(request["output"]["format"], "json_schema")
        schema = request["output"]["schema"]
        self.assertEqual(set(schema["properties"]), set(schema["required"]))
        self.assertEqual(request["requirements"], {"provider": "openai", "model": "model"})
        pilot["parameters"] = {"upstream_provider": "anthropic"}
        anthropic = (await self.call(dict(params, disposition="COMPOSED DISPOSITION")))["request"]
        self.assertIn("Omit every field", anthropic["messages"][0]["content"])
        self.assertTrue(anthropic["messages"][0]["content"].startswith("COMPOSED DISPOSITION"))
        self.assertNotIn("FRAMEWORK", anthropic["messages"][0]["content"])
        self.assertNotIn("PILOT", anthropic["messages"][0]["content"])
        self.assertNotIn("anyOf", json.dumps(anthropic["output"]["schema"]))
