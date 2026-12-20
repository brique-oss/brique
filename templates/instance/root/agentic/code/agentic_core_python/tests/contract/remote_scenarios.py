"""The remote instances of a pilot (agentic/pilot/document/remote_instances.md): declared in the pilot_definition, discovered with the pilot's own
vocabulary.query and meaning.query, addressed with the field instance of an intention; the receiving instance decides.

A mixin of PilotActivateContract (test_pilot_activate.py): its tests count for the contract of pilot.activate. The other instances are
capacities of the fake engine under their external reference (@ext_peer:/root/...), as the engine routes them.
"""
import asyncio
import json

from .harness import covers
from tests.fake_engine import PILOT_ID
from substrate import remote
from substrate.errors import InvalidRequest
import pilot_activate
from decision_normalize import normalize_output
from decision_validate import validate_output

PEER, SLOW = "@ext_peer", "@ext_slow"
LOCAL_VOCABULARY = {"reasoning": {"method": ["deduction"]}}
PEER_VOCABULARY = {"reasoning": {"method": ["constraint_resolution", "deduction"]}, "planning": {"method": ["decomposition"]}}


def _out(content):
    return {"response": {"output": {"format": "json", "content": content}}}


def _say(text="done"):
    return _out({"messages": [{"to": "user:1", "kind": "user", "content": text}]})


def _intend(*intentions):
    return _out({"intentions": list(intentions)})


class RemoteScenarios:

    def declare(self, *addresses, **pilot):
        data = self.e.matters[PILOT_ID]["data"]
        data["remote_instances"] = [{"address": a, "description": f"the instance {a}"} for a in addresses]
        data.setdefault("limits", {})["remote_discovery_timeout_s"] = 1
        data.update(pilot)

    def peer(self, address, cap, answer):
        async def fn(_port, params):
            self.remote_calls.append((address, cap, params))
            if answer == "never":
                await asyncio.sleep(30)                     # a stopped instance: no answer at all
            return answer(params) if callable(answer) else answer
        self.e.caps[f"{address}:{cap}"] = fn

    def lines(self, kind):
        return [m for m in self.w.journal("c1") if m["kind"] == kind]

    def schema_item(self, request):
        return remote.intention_item(request["output"]["schema"])

    @covers("Remote instances (/root/agentic/pilot/document/remote_instances)")
    async def test_without_remote_instances_nothing_changes(self):
        self.remote_calls = []
        self.e.cognitive_vocabulary = LOCAL_VOCABULARY
        self.script = [_intend({"id": "v", "target_capacity": "/root/vocabulary.query", "parameters": {"axis": "objective", "path": "cognition"},
                                "await_response": True}), _say()]
        await self.activate()
        request = self.requests[0]
        self.assertNotIn("instance", self.schema_item(request)["properties"])               # the model is not even offered the field
        self.assertNotIn("## Remote instances", request["messages"][0]["content"])
        self.assertTrue(request["messages"][0]["content"].endswith(pilot_activate.cognitive_section(LOCAL_VOCABULARY, None)))
        response = self.lines("capacity_response")[0]
        self.assertEqual(response["content"]["response"]["payload"]["vocabulary"], LOCAL_VOCABULARY)   # the local answer as it came, nothing added
        self.assertNotIn("instance", response["content"])
        self.assertEqual(self.remote_calls, [])

    @covers("Remote instances (/root/agentic/pilot/document/remote_instances)")
    async def test_an_intention_names_its_instance_and_is_sent_there(self):
        self.remote_calls = []
        self.declare(PEER)
        self.peer(PEER, "/root/tools/echo", {"echo": "from peer"})
        self.script = [_intend({"id": "r", "target_capacity": "/root/tools/echo", "instance": PEER, "parameters": {"x": 1}, "await_response": True}),
                       _say()]
        await self.activate()
        self.assertEqual(self.remote_calls, [(PEER, "/root/tools/echo", {"x": 1})])           # sent to @ext_peer:/root/tools/echo
        self.assertEqual(self.tool_calls, [])                                                # never to the local capacity of the same name
        system = self.requests[0]["messages"][0]["content"]
        self.assertIn("## Remote instances", system)
        self.assertIn(f"- {PEER}: the instance {PEER}", system)
        self.assertIn("instance", self.schema_item(self.requests[0])["properties"])
        intention = self.lines("capacity_intention")[0]
        self.assertEqual((intention["content"]["instance"], intention["content"]["target_capacity"]), (PEER, "/root/tools/echo"))
        response = self.lines("capacity_response")[0]
        self.assertEqual(response["content"]["instance"], PEER)
        self.assertEqual(response["content"]["response"]["payload"], {"echo": "from peer"})

    @covers("The instance that receives an intention decides it with its own security policy")
    async def test_the_receiver_decides_the_local_policy_applies_to_local_intentions_only(self):
        self.remote_calls = []
        self.declare(PEER, forbidden_capacities=["/root/tools/*"])
        self.peer(PEER, "/root/tools/echo", {"echo": "allowed over there"})
        self.script = [_intend({"id": "r", "target_capacity": "/root/tools/echo", "instance": PEER, "parameters": {}, "await_response": True}), _say()]
        await self.activate()
        self.assertEqual(len(self.remote_calls), 1)                                          # the local policy does not judge another instance
        self.assertEqual(pilot_activate._refusal_of({"target_capacity": "/root/tools/echo"}, [], ["/root/tools/*"], [], []),
                         "forbidden by the pilot policy (/root/tools/*)")                     # and still judges a local intention
        self.assertIsNone(pilot_activate._refusal_of({"target_capacity": "/root/mcp/x", "instance": PEER}, [], [], [], []))
        with self.assertRaises(InvalidRequest) as undeclared:                                # not declared: nowhere to send it, before any effect
            validate_output({"intentions": [{"id": "u", "target_capacity": "/root/tools/echo", "instance": "@ext_bob",
                                                            "parameters": {}, "await_response": True, "target_type": "user"}]}, None, [PEER])
        self.assertIn("@ext_bob", undeclared.exception.message)
        with self.assertRaises(InvalidRequest):                                              # an external address is never a target_capacity
            validate_output({"intentions": [{"id": "u", "target_capacity": f"{PEER}:/root/tools/echo", "parameters": {},
                                                            "await_response": True, "target_type": "user"}]}, None, [PEER])

    @covers("vocabulary.query and meaning.query without instance are discovery over every instance",
            "The cognitive vocabulary of the world (vocabulary.query, axis objective, path cognition) is collected by the runtime once per effective activation")
    async def test_discovery_asks_every_instance_merges_the_vocabulary_and_tags_the_rows(self):
        self.remote_calls = []
        self.declare(PEER, SLOW)
        self.e.cognitive_vocabulary = LOCAL_VOCABULARY
        self.peer(PEER, "/root/vocabulary.query", lambda p: {"axis": p["axis"], "path": p["path"], "vocabulary": PEER_VOCABULARY})
        self.peer(SLOW, "/root/vocabulary.query", "never")
        row = {"ctx_id": "/root/reasoning/prolog", "element_type": "capacity", "name": "logic.solve"}

        async def local_meaning(_port, _params):
            return {"result": [dict(row, name="local.solve")]}
        self.e.caps["/root/meaning.query"] = local_meaning
        self.peer(PEER, "/root/meaning.query", {"result": [row], "truncated": True})
        self.peer(SLOW, "/root/meaning.query", "never")
        query = {"ctx_id": "/root", "ctx_mode": "subtree", "limit": 10}
        self.script = [_intend({"id": "v", "target_capacity": "/root/vocabulary.query", "parameters": {"axis": "objective", "path": "cognition"},
                                "await_response": True},
                               {"id": "q", "target_capacity": "/root/meaning.query", "parameters": query, "await_response": True},
                               {"id": "o", "target_capacity": "/root/meaning.query", "instance": PEER, "parameters": query, "await_response": True}),
                       _say()]
        started = asyncio.get_running_loop().time()
        await self.activate()
        self.assertLess(asyncio.get_running_loop().time() - started, 8)                      # a stopped instance holds nothing past its bound

        merged = {"planning": {"method": ["decomposition"]}, "reasoning": {"method": ["constraint_resolution", "deduction"]}}
        system = self.requests[0]["messages"][0]["content"]                                  # the vocabulary of the activation: merged, who answered
        self.assertIn("merged over the instances: local, @ext_peer.\nNot connected: @ext_slow (timeout).", system)
        self.assertTrue(system.endswith(json.dumps(merged, ensure_ascii=False, sort_keys=True)))

        answers = {r["correlation"]["intention_id"]: r["content"]["response"]["payload"] for r in self.lines("capacity_response")}
        self.assertEqual(answers["v"]["vocabulary"], merged)                                 # one vocabulary, the union under each path
        self.assertEqual((answers["v"]["connected"], answers["v"]["not_connected"]), (["local", PEER], {SLOW: "timeout"}))
        self.assertEqual([(r["instance"], r["name"]) for r in answers["q"]["result"]], [("local", "local.solve"), (PEER, "logic.solve")])
        self.assertEqual(answers["q"]["result"][1]["ctx_id"], "/root/reasoning/prolog")      # the path over there, unchanged
        self.assertEqual(answers["q"]["truncated"], [PEER])
        self.assertEqual([(r["instance"], r["name"]) for r in answers["o"]["result"]], [(PEER, "logic.solve")])   # named: only that instance
        self.assertEqual(answers["o"]["connected"], [PEER])

    async def test_a_discovery_no_instance_answered_is_an_error_and_merging_is_deterministic(self):
        answers = [("local", None, "unavailable"), (PEER, None, "timeout")]
        response = remote.discovery_response(remote.VOCABULARY_QUERY, {"axis": "objective", "path": "cognition"}, answers)
        self.assertEqual((response["status"], response["error"]["details"]["not_connected"]), ("error", {"local": "unavailable", PEER: "timeout"}))
        a, b = {"x": {"y": ["b", "a"]}}, {"x": {"y": ["c", "a"], "z": ["d"]}}
        self.assertEqual(remote.merge_vocabulary([a, b]), remote.merge_vocabulary([b, a]))
        self.assertEqual(remote.merge_vocabulary([a, b]), {"x": {"y": ["a", "b", "c"], "z": ["d"]}})

    @covers("A Capacity pilot addresses its own instance only")
    def test_a_capacity_pilot_addresses_its_own_instance_only(self):
        intention = {"id": "r", "target_capacity": "/root/tools/echo", "instance": PEER, "parameters": {}, "await_response": True, "target_type": "user"}
        with self.assertRaises(InvalidRequest):                                              # a plan's output is validated without instances
            validate_output({"intentions": [intention]})
        local = dict(intention, instance="local")
        self.assertEqual(validate_output({"intentions": [local]})["intentions"][0]["instance"], "local")

    def test_an_address_is_an_external_principal_name(self):
        for good in ("@ext_peer", "@ext_alice~desk", "@ext_a.b-c_d"):
            self.assertTrue(remote.valid_address(good), good)
        for bad in ("local", "ext_peer", "@ext_", "@ext_peer:/root", "@ext_a/b", "@ext_a~", 7):
            self.assertFalse(remote.valid_address(bad), bad)
        self.assertEqual(remote.addresses({"remote_instances": [{"address": PEER}, {"address": PEER}, {"address": "bad"}]}), [PEER])
        self.assertEqual(remote.timeout_of({"limits": {"remote_discovery_timeout_s": 600}}), 60.0)
        self.assertEqual(remote.timeout_of({}), 5.0)

    def test_memory_never_captures_an_element_of_another_instance(self):
        from substrate import evocation
        config = {"capacities": True, "matters": True, "contexts": True}
        line = lambda **extra: {"kind": "capacity_intention", "content": dict({"id": "i", "target_capacity": "/root/tools/echo", "parameters": {},  # noqa: E731
                                                                              "await_response": True}, **extra)}
        local, _ = evocation.encounters([line()], config)
        there, contexts = evocation.encounters([line(instance=PEER)], config)
        self.assertTrue(local)                                                               # a local Capacity is an encounter
        self.assertEqual((there, contexts), ([], []))                                        # the same name on another instance is not
