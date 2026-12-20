from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError

import importlib.util

_support_path = Path(__file__).resolve().parents[2] / "test" / "_agentic_contract_support.py"
_support_spec = importlib.util.spec_from_file_location("_agentic_contract_support", _support_path)
_support = importlib.util.module_from_spec(_support_spec)
_support_spec.loader.exec_module(_support)
journal_message = _support.journal_message


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class ContinuityProjectContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/continuity/continuity.project"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        pilot_descriptor = {
            "objective": {"name": "pilot_default", "type": "pilot_definition"},
            "functional": {"format": "json", "schema_ref": "/root/agentic/pilot/schema/pilot_definition_data"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        framework_descriptor = {
            "objective": {"name": "pilot_framework", "type": "framework"},
            "functional": {"format": "text"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create("pilot_default", pilot_descriptor, {}, context="/root/agentic")
        await self.port.matter_create("pilot_framework", framework_descriptor, "FRAMEWORK TEXT", context="/root/agentic/prompt")
        revision = self.engine.next_revision()
        self.engine.structures[("/root/agentic", "continuities")] = {
            "functional": {"items": []}, "brique": {"revision": revision}, "revision": revision,
        }

    async def create(self, continuity_id, **overrides):
        params = {
            "continuity_id": continuity_id,
            "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": {"goal": continuity_id},
        }
        params.update(overrides)
        return await self.wrapper.call("/root/agentic/continuity/continuity.create", params)


    async def seed_projection_world(self):
        await self.create("par")
        await self.create("c1", parent_id="par")
        await self.create("k", parent_id="c1")
        self.engine.matters[("/root/agentic", "journal_c1")]["lines"] = sorted([
            journal_message(3, "m3", "capacity_response", {"response": {"status": "ok"}}),
            journal_message(1, "framework_c1", "framework", {"text": "FRAME", "source": "fixture"}),
            journal_message(2, "m1", "user", "Hello, here is a very long original message."),
            journal_message(4, "m2", "pilot", {"event": "message_out"}),
            journal_message(5, "m4", "capacity_intention", {"id": "i1"}),
            journal_message(6, "m5", "error", {"event": "validation_error"}),
            journal_message(7, "m6", "event", {"event": "run_recovered"}),
        ], key=lambda item: item["seq"])
        self.engine.matters[("/root/agentic", "journal_par")]["lines"] = [
            journal_message(1, "framework_par", "framework", {"text": "FRAME", "source": "fixture"}),
            journal_message(2, "par1", content="from the parent"),
        ]
        self.engine.matters[("/root/agentic", "journal_k")]["lines"] = [
            journal_message(1, "framework_k", "framework", {"text": "FRAME", "source": "fixture"}),
            journal_message(2, "k1", content="from the child"),
        ]
        # Preconditions are laid directly in the experimental engine. Restarting
        # removes the implementation cache so the wrapper reconstructs its view
        # exclusively from those durable Matters.
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)

    async def project(self, projection=None, **extra):
        params = {"continuity_id": "c1", "projection": projection or {}}
        params.update(extra)
        return await self.call(params)

    @covers(
        {"id": "morphing:b84f1e774b20", "description": "A complete continuity history and deterministic projection definition become a bounded reproducible contextual view."},
        {"id": "invariants:f3eaaa83cb9a", "description": "continuity.project never mutates the continuity header, journal, mailbox or runtime Matters, and never reads pilot_definition."},
        {"id": "invariants:9d1ea99df726", "description": "The journal remains the source of truth."},
        {"id": "invariants:f172c92c5197", "description": "Projection is deterministic for the same source state, definition, mode, and budget."},
        {"id": "invariants:d74eb1d7f389", "description": "Projection performs no LLM inference."},
        {"id": "invariants:53641d8e9db3", "description": "Projection performs no cognitive summarization."},
        {"id": "invariants:8e073442bdac", "description": "Projection never reformulates message meaning."},
        {"id": "invariants:c5ce48e1a350", "description": "Projection never decides importance through semantic reasoning."},
        {"id": "invariants:db0307e6f08f", "description": "Canonical relative message order follows message.seq."},
        {"id": "invariants:b5c2f009cfe7", "description": "By default the projection takes the whole continuity, the thread of the LLM: the lines of kind user, pilot, capacity_intention, capacity_response, continuity, summary, prompt and completion. The follow-up kinds (event, projection, error, control) stay in the journal and are not part of it unless the projection asks for them explicitly through include_kinds, in which case they are read from the journal."},
        {"id": "success:2b992939f70e", "description": "Only explicitly eligible messages are selected."},
        {"id": "success:2ecb27922ea4", "description": "selected_message_ids identifies the durable source messages represented by the result."},
        {"id": "success:91f95fde5779", "description": "A projection selecting no messages is a valid result."},
    )
    async def test_projection_is_read_only_verbatim_deterministic_and_ordered(self):
        await self.seed_projection_world()
        before = self.engine.snapshot()
        self.engine.observations.clear()
        first = await self.project()
        second = await self.project()
        self.assertEqual(first, second)
        self.assertEqual(first["selected_message_ids"], ["framework_c1", "m1", "m3", "m2", "m4"])
        stored = {item["id"]: item for item in self.engine.matters[("/root/agentic", "journal_c1")]["lines"]}
        self.assertEqual(first["projection"]["messages"], [stored[item] for item in first["selected_message_ids"]])
        self.assertEqual((await self.project({"include_kinds": ["error", "event"]}))["selected_message_ids"], ["framework_c1", "m5", "m6"])
        self.assertEqual((await self.project({"include_kinds": ["control"]}))["selected_message_ids"], ["framework_c1"])
        self.assertEqual(self.engine.snapshot(), before)
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertFalse(any(ref.startswith("/root/llm/") for ref in called))
        self.assertNotIn("/root/agentic/cognition/pilot.infer", called)

    @covers(
        {"id": "invariants:0ef3cd414217", "description": "The pinned lines (kind framework, the cognitive frame) are always carried first by a projection, whatever its filters, limit or budget; the budget never counts them."},
        {"id": "success:3e1058c551e2", "description": "The selected view is deterministically reduced when required by budget."},
    )
    async def test_framework_is_pinned_and_budget_reduces_only_other_messages(self):
        await self.seed_projection_world()
        for definition in (
            {"exclude_kinds": ["framework"]}, {"limit": 0}, {"min_seq": 5},
            {"message_ids": ["m4"]}, {"from": ["nobody"]},
        ):
            result = await self.project(definition)
            self.assertEqual(result["selected_message_ids"][0], "framework_c1")
            self.assertEqual(result["selected_message_ids"].count("framework_c1"), 1)
        bounded = await self.project({}, budget=1)
        self.assertEqual(bounded["selected_message_ids"], ["framework_c1"])
        self.assertGreater(bounded["omitted_count"], 0)

    @covers(
        {"id": "invariants:1a7bc4d79f4e", "description": "Parent and child continuities are not included unless explicitly requested."},
        {"id": "invariants:52ad06b34d1c", "description": "A dynamic projection never modifies the default projection supplied by the caller."},
        {"id": "success:5df15b0670cd", "description": "The effective projection definition is resolved from mode, default projection, and requested projection."},
    )
    async def test_related_continuities_and_default_definition_are_explicit(self):
        await self.seed_projection_world()
        self.assertNotIn("related", (await self.project())["projection"])
        related = await self.project({"include_children": True, "include_parent": True})
        self.assertEqual({item["continuity_id"] for item in related["projection"]["related"]}, {"par", "k"})
        default = {"exclude_kinds": ["error"]}
        merged = await self.project({"exclude_kinds": ["pilot"]}, default_projection=default)
        self.assertEqual(merged["projection"]["definition"]["exclude_kinds"], ["error", "pilot"])
        self.assertEqual(default, {"exclude_kinds": ["error"]})
        replaced = await self.project({"exclude_kinds": ["pilot"]}, default_projection=default, mode="replace")
        self.assertEqual(replaced["projection"]["definition"]["exclude_kinds"], ["pilot"])

    @covers(
        {"id": "failure:371590928d46", "description": "Fails if the bound continuity does not correspond to continuity_id."},
        {"id": "failure:03c37b6ee72a", "description": "Fails if projection or mode is structurally invalid."},
        {"id": "failure:9996ddbbb1d9", "description": "Fails if an explicitly referenced related continuity cannot be resolved."},
        {"id": "failure:f51159dc7306", "description": "Fails if budget is invalid."},
        {"id": "failure:532ad8570aa2", "description": "Does not alter any Matter when projection fails."},
    )
    async def test_invalid_requests_fail_without_mutation(self):
        await self.seed_projection_world()
        before = self.engine.snapshot()
        requests = (
            {"continuity_id": "ghost", "projection": {}},
            {"continuity_id": "c1", "projection": {"selection": "middle"}},
            {"continuity_id": "c1", "projection": {}, "mode": "append"},
            {"continuity_id": "c1", "projection": {"continuity_ids": ["ghost"]}},
            {"continuity_id": "c1", "projection": {}, "budget": 0},
        )
        for params in requests:
            with self.subTest(params=params):
                answer = await self.response(params)
                self.assertEqual(answer["status"], "error")
                self.assertIn(answer["error"]["code"], {"invalid", "not_found"})
                self.assertEqual(self.engine.snapshot(), before)
