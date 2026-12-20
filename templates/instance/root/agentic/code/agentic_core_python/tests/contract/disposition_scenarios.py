"""The explicit initial disposition of a Matter pilot (agentic/prompt/document/prompt_composition.md): prompt_matters composes the disposition from
text Matters, in order, joined by a blank line, then the inline prompt; the pinned framework is no longer given to that pilot.

A mixin of PilotActivateContract (test_pilot_activate.py): its tests count for the contract of pilot.activate.
"""
import copy
import json

from .harness import PILOT_ID, covers, entry, message
import prompt_compose as disposition
from substrate.errors import ConfigurationError
import pilot_activate

PROMPT = "/root/agentic/prompt"
A, B = "# World\n\nThe world is a medium.\n", "# Operation\n\nRetrieve, do not recall. Éléments, 世界, ✓.\n"


def _say(text="done"):
    return {"response": {"output": {"format": "json", "content": {"messages": [{"to": "user:1", "kind": "user", "content": text}]}}}}


class DispositionScenarios:

    def compose(self, *ids, prompt=None, drop_prompt=True, **texts):
        data = self.e.matters[PILOT_ID]["data"]
        data["prompt_matters"] = [{"context": PROMPT, "id": i} for i in ids]
        if drop_prompt:
            data.pop("prompt", None)
        if prompt is not None:
            data["prompt"] = prompt
        for name, text in texts.items():
            self.e.texts[(PROMPT, name)] = text

    def framed(self):
        self.w.full("c1", messages=[message(1, "framework_c1", kind="framework", content={"text": "THE LEGACY FRAME", "source": "s"}),
                                    message(2, "m1")], entries=[entry("m1")])

    def system(self, n=0):
        return self.requests[n]["messages"][0]["content"]

    @covers("Explicit initial disposition (/root/agentic/prompt/document/prompt_composition)")
    async def test_the_disposition_is_the_matters_in_order_then_the_inline_prompt_and_no_legacy_frame(self):
        self.framed()
        self.compose("world", "operation", prompt="ACTIVITY PART", world=A, operation=B)
        await self.activate()
        system = self.system()
        self.assertTrue(system.startswith(A + "\n\n" + B + "\n\nACTIVITY PART\n\n"), system[:300])     # exactly A, blank line, B, blank line, C
        self.assertNotIn("THE LEGACY FRAME", json.dumps(self.requests[0]))                             # neither in the system text nor in the history
        self.assertIn("Reply with one JSON object", system)                                            # the runtime parts follow, unchanged
        self.assertIn("Initial intention:", system)

    async def test_a_list_alone_is_a_valid_disposition(self):
        self.framed()
        self.compose("world", world=A)
        await self.activate()
        self.assertTrue(self.system().startswith(A + "\n\nReply with one JSON object"), self.system()[:200])
        # a legacy pilot_definition is every other test of PilotActivateContract: none of them names prompt_matters

    @covers("Fails the current treatment with a configuration error (code configuration, reason pilot_configuration)")
    async def test_an_unreadable_or_malformed_composition_fails_the_treatment_before_any_inference(self):
        cases = {
            "missing": ({"prompt_matters": [{"context": PROMPT, "id": "world"}, {"context": PROMPT, "id": "absent"}]}, 1, "absent"),
            "empty": ({"prompt_matters": [{"context": PROMPT, "id": "blank"}]}, 0, "blank"),
            "empty list": ({"prompt_matters": []}, None, None),
            "null": ({"prompt_matters": None}, None, None),
            "duplicate": ({"prompt_matters": [{"context": PROMPT, "id": "world"}, {"context": PROMPT, "id": "world"}]}, 1, "world"),
            "path": ({"prompt_matters": [{"context": "/root/agentic/../x", "id": "world"}]}, 0, "world"),
            "wildcard": ({"prompt_matters": [{"context": "/root/*", "id": "world"}]}, 0, "world"),
            "extra field": ({"prompt_matters": [{"context": PROMPT, "id": "world", "instance": "@ext_x"}]}, 0, "world"),
            "no id": ({"prompt_matters": [{"context": PROMPT}]}, 0, None),
            "prompt type": ({"prompt_matters": [{"context": PROMPT, "id": "world"}], "prompt": {"not": "text"}}, None, None),
        }
        for label, (fields, index, name) in cases.items():
            with self.subTest(case=label):
                await self.asyncSetUp()
                self.e.texts[(PROMPT, "world")], self.e.texts[(PROMPT, "blank")] = A, "  \n\t\n"
                self.e.matters[PILOT_ID]["data"].pop("prompt", None)
                self.e.matters[PILOT_ID]["data"].update(fields)
                out = await self.activate()
                self.assertEqual(self.requests, [])                                                  # no inference at all
                self.assertNotEqual(out["status"], "deleted")                                       # a configuration failure is never a deletion
                failed = [m["content"] for m in self.w.journal("c1") if m["kind"] == "error" and m["content"].get("event") == "treatment_failed"]
                self.assertTrue(failed and "configuration/pilot_configuration" in failed[0]["error"], failed)
                if name is not None:
                    self.assertIn(f"prompt_matters[{index}]", failed[0]["error"])
                    self.assertIn(name, failed[0]["error"])
                self.assertIn(self.rt()["status"], ("idle",))                                        # ownership released

    async def test_the_composition_is_stable_for_an_activation_and_renewed_at_the_next(self):
        self.compose("world", world=A)

        def edit_then_answer(request):
            self.e.texts[(PROMPT, "world")] = "EDITED DURING THE ACTIVATION\n"
            return _say("first")
        self.script = [{"response": {"output": {"format": "json", "content": {
            "intentions": [{"id": "i1", "target_capacity": "/root/tools/echo", "parameters": {}, "await_response": True}]}}}},
            edit_then_answer, _say("done")]
        await self.activate()
        self.assertGreaterEqual(len(self.requests), 2)
        self.assertTrue(all(r["messages"][0]["content"].startswith(A) for r in self.requests))       # the activation keeps what it composed
        await self.p.call_capacity("/root/agentic/mailbox/mailbox.send", {"continuity_id": "c1", "message": {"id": "m2", "kind": "user", "from": "user:1",
                                                                                                    "content": "again"}, "wake": False})
        await self.activate()
        self.assertTrue(self.requests[-1]["messages"][0]["content"].startswith("EDITED DURING THE ACTIVATION"))   # the next one sees the edit

    async def test_set_pilot_resolves_the_new_pilot_and_keeps_no_fragment_of_the_previous_one(self):
        self.framed()
        self.compose("world", world=A)
        legacy = copy.deepcopy(self.e.matters[PILOT_ID])
        legacy["data"].update(id="pilot_legacy", prompt="LEGACY PILOT")
        legacy["data"].pop("prompt_matters", None)
        self.e.matters["pilot_legacy"] = legacy
        explicit = copy.deepcopy(self.e.matters[PILOT_ID])
        explicit["data"].update(id="pilot_other", prompt_matters=[{"context": PROMPT, "id": "operation"}])
        self.e.matters["pilot_other"] = explicit
        self.e.texts[(PROMPT, "operation")] = B
        for target, starts in (("pilot_legacy", "THE LEGACY FRAME\n\nLEGACY PILOT"), ("pilot_other", B)):
            with self.subTest(target=target):
                await self.asyncSetUp()
                self.framed()
                self.compose("world", world=A)
                self.e.matters["pilot_legacy"], self.e.matters["pilot_other"] = legacy, explicit
                self.e.texts[(PROMPT, "operation")] = B
                self.w.full("c1", messages=[message(1, "framework_c1", kind="framework", content={"text": "THE LEGACY FRAME", "source": "s"}),
                                            message(2, "m1"), message(3, "ctl", kind="control",
                                                                       content={"action": "set_pilot", "pilot_ref": {"context": "/root/agentic", "matter_id": target}})],
                            entries=[entry("m1"), entry("ctl", priority="control")])
                await self.activate()
                system = self.system()
                self.assertTrue(system.startswith(starts), system[:120])
                self.assertNotIn("The world is a medium", system)                                    # nothing of the previous composition

    async def test_a_capacity_pilot_composes_nothing(self):
        class Ctx:
            capacity_ref = {"context": "/root/x", "capacity": "plan"}
            pilot = {"prompt_matters": [{"context": PROMPT, "id": "absent"}]}
            port = None
            disposition = "stale"
            disposition_error = ConfigurationError("stale")
        ctx = Ctx()
        await pilot_activate._compose_disposition(ctx)
        self.assertEqual((ctx.disposition, ctx.disposition_error), (None, None))
        self.assertIsNone(disposition.references({"prompt": "legacy"}))

    async def test_any_local_context_and_a_long_unicode_substance_are_read_verbatim(self):
        long = "# Domaine\n\n" + "Éléments distribués, 世界, ✓ — ligne.\n" * 3000 + "   \n"
        self.e.matters[PILOT_ID]["data"]["prompt_matters"] = [{"context": "/root/test/prompts", "id": "domain"}]
        self.e.matters[PILOT_ID]["data"].pop("prompt", None)
        self.e.texts[("/root/test/prompts", "domain")] = long
        await self.activate()
        self.assertTrue(self.system().startswith(long + "\n\nReply with one JSON object"))           # verbatim: no trim, no rewrite

    async def test_the_compaction_keeps_the_composed_disposition(self):
        from .test_pilot_activate import say, wrap
        self.limits(context_tokens=1000)
        self.compose("world", world=A)
        self.w.full("c1", messages=[message(1, "framework_c1", kind="framework", content={"text": "THE LEGACY FRAME", "source": "s"}),
                                    message(2, "m1"), message(3, "m2")], entries=[entry("m1"), entry("m2")])
        self.script = [lambda r: wrap({"succession": {"summary": "s"}}) if "too full" in r["messages"][-1]["content"] else self.with_usage(say(), 900)]
        self.e.caps["/root/agentic/runtime/pilot.activate"] = pilot_activate.run
        await self.activate()
        await self.e.drain()
        compactions = [r for r in self.requests if "too full" in r["messages"][-1]["content"]]
        self.assertEqual(len(compactions), 1)
        self.assertEqual(compactions[0]["messages"][0], self.requests[0]["messages"][0])                # the same composed system text
        self.assertTrue(all(r["messages"][0]["content"].startswith(A) for r in self.requests))          # the successor composes again
        self.assertNotIn("THE LEGACY FRAME", json.dumps(self.requests))

    async def test_compaction_never_falls_back_to_the_legacy_frame(self):
        class Ctx:
            disposition_error = ConfigurationError("prompt_matters[0] is empty")
            compaction_failed = False
            mcp_projection = None
        ctx = Ctx()
        ctx.port, ctx.cid, ctx.ids = self.p, "c1", type("I", (), {"continuity": "continuity_c1"})()
        traces = []

        async def trace(port, cid, kind, content):
            traces.append(content)
        original, pilot_activate.append_trace = pilot_activate.append_trace, trace
        original_project, pilot_activate._project = pilot_activate._project, (lambda *a: _none())
        try:
            self.assertEqual(await pilot_activate._compact(ctx), "failed")
        finally:
            pilot_activate.append_trace, pilot_activate._project = original, original_project
        self.assertEqual(self.requests, [])
        self.assertEqual(traces[0]["event"], "compaction_failed")


async def _none():
    return {}

    async def test_the_inline_prompt_is_appended_as_it_is_when_it_is_a_non_empty_string(self):
        for prompt, expected in (("", A), ("  \n", A + "\n\n  \n"), ("C", A + "\n\nC")):
            with self.subTest(prompt=prompt):
                await self.asyncSetUp()
                self.compose("world", prompt=prompt, world=A)
                await self.activate()
                self.assertTrue(self.system().startswith(expected + "\n\nReply with one JSON object"), self.system()[:120])
