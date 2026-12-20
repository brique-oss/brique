from __future__ import annotations

from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


class PromptComposeContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = "/root/agentic/prompt/prompt.compose"

    async def create_prompt(self, context, name, text):
        descriptor = {
            "objective": {"name": name, "type": "prompt"},
            "functional": {"format": "text"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create(name, descriptor, text, context=context)
        return {"context": context, "id": name}

    @covers(
        {"id": "morphing:e26fea566414", "description": "An ordered list of Matter references becomes the exact text of the initial disposition, or an explicit configuration failure."},
        {"id": "invariants:199b9c1b5d3a", "description": "Each substance is read verbatim through the port (matter_read_text), in any local Context, never from the filesystem; the order is kept, nothing is sorted, deduplicated, trimmed inside, interpolated or expanded."},
        {"id": "invariants:f56b936b53bc", "description": "No LLM inference; nothing is written: neither the stored definition nor the source Matters."},
        {"id": "success:cda10aa3bb09", "description": "The ordered text substances and a non-empty optional prompt are joined with a blank line."},
    )
    async def test_composes_exact_text_in_declared_order_without_mutation(self):
        first = await self.create_prompt("/root/agentic/prompt", "z", "  first\n{literal} ")
        second = await self.create_prompt("/root/agentic", "a", "second\n")
        before = self.engine.snapshot()
        self.engine.observations.clear()
        self.assertEqual(await self.call({"prompt_matters": [first, second], "prompt": "  final "}),
                         {"disposition": "  first\n{literal} \n\nsecond\n\n\n  final "})
        self.assertEqual(self.engine.snapshot(), before)
        self.assertEqual([o["target"] for o in self.engine.observations if o["kind"] == "matter_read"],
                         ["/root/agentic/prompt/z", "/root/agentic/a"])
        self.assertEqual([o["capacity_ref"] for o in self.engine.observations if o["kind"] == "capacity_call"],
                         [self.CAPACITY_REF])
        self.assertEqual(await self.call({"prompt_matters": [first, second], "prompt": None}),
                         {"disposition": "  first\n{literal} \n\nsecond\n"})

    @covers({"id": "success:1a5d9ab3ad94", "description": "When prompt_matters is absent, disposition is null and no Matter is read."})
    async def test_absent_prompt_matters_selects_legacy_disposition(self):
        self.engine.observations.clear()
        self.assertEqual(await self.call({"prompt": "legacy"}), {"disposition": None})
        self.assertFalse(any(o["kind"] == "matter_read" for o in self.engine.observations))

    @covers({"id": "failure:4963782c3765", "description": "A malformed prompt_matters list or prompt yields configuration / pilot_configuration with problem invalid_prompt_matters; errors concerning a reference include its index, context and matter_id."})
    async def test_malformed_references_fail_before_reading(self):
        ref = {"context": "/root/agentic/prompt", "id": "z"}
        cases = [
            ({"prompt_matters": None}, None),
            ({"prompt_matters": []}, None),
            ({"prompt_matters": [ref], "prompt": 3}, None),
            ({"prompt_matters": [ref, ref]}, 1),
            ({"prompt_matters": [{"context": "/root/../root", "id": "z"}]}, 0),
            ({"prompt_matters": [{"context": "/root", "id": "x/y"}]}, 0),
        ]
        for params, index in cases:
            with self.subTest(params=params):
                self.engine.observations.clear()
                response = await self.response(params)
                self.assertEqual((response["status"], response["error"]["code"]), ("error", "configuration"))
                details = response["error"]["details"]
                self.assertEqual((details["reason"], details["problem"]), ("pilot_configuration", "invalid_prompt_matters"))
                if index is not None:
                    reference = params["prompt_matters"][index]
                    self.assertEqual((details["index"], details["context"], details["matter_id"]),
                                     (index, reference["context"], reference["id"]))
                self.assertFalse(any(o["kind"] == "matter_read" for o in self.engine.observations))

    @covers({"id": "failure:0831f109fdfb", "description": "A missing, refused, empty or whitespace-only substance is a configuration failure naming its index, context and matter_id: never dropped, never replaced by the legacy prompt."})
    async def test_unreadable_or_empty_matter_fails_without_fallback(self):
        valid = await self.create_prompt("/root/agentic/prompt", "valid", "text")
        empty = await self.create_prompt("/root/agentic/prompt", "empty", "")
        blank = await self.create_prompt("/root/agentic/prompt", "blank", " \n\t")
        missing = {"context": "/root/agentic/prompt", "id": "missing"}
        refused = await self.create_prompt("/root/agentic/prompt", "refused", "text")
        self.engine.inject("matter.read", "/root/agentic/prompt/refused", FakeEngineError("unauthorized", "refused"))
        before = self.engine.snapshot()
        for ref, problem in [(missing, "prompt_matter_unreadable"), (refused, "prompt_matter_unreadable"),
                             (empty, "prompt_matter_empty"), (blank, "prompt_matter_empty")]:
            with self.subTest(ref=ref):
                response = await self.response({"prompt_matters": [valid, ref], "prompt": "fallback"})
                self.assertEqual((response["status"], response["error"]["code"]), ("error", "configuration"))
                details = response["error"]["details"]
                self.assertEqual((details["reason"], details["problem"]), ("pilot_configuration", problem))
                self.assertEqual((details["index"], details["context"], details["matter_id"]),
                                 (1, ref["context"], ref["id"]))
                self.assertEqual(self.engine.snapshot(), before)
