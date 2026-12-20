from __future__ import annotations

import json
import tempfile
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class MemoryPrepareMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/memory/memory.prepare'

    @covers({"id": "failure:19d737a8047b", "description": "invalid: context missing or not an absolute canonical path, an element that is not an element_ref of kind capacity or matter."}, capacity="/root/agentic/memory/memory.prepare")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class MemoryPrepareContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/memory/memory.prepare"

    async def configure_experiment(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="brique-memory-prepare-")
        directory = Path(self.temporary.name)
        descriptor = {
            "objective": {"name": "memory_memorize", "type": "prompt"},
            "functional": {"format": "text"}, "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create("memory_memorize", descriptor, "QUALIFY MEMORY", context="/root/agentic/prompt")
        self.calls = []
        self.vocabulary_error = None
        self.memory_paths = {}
        for name in ("past", "past_two"):
            path = directory / f"{name}.memory"
            path.write_text(json.dumps({"evocation": f"{name} lesson", "description": name, "experience": name}), encoding="utf-8")
            self.memory_paths[name] = str(path)

        async def schemas(_port, params):
            self.calls.append(("schemas", params))
            result = []
            for item in params.get("input") or []:
                name = item["element_name"]
                result.append({
                    "element_name": name, "ok": True,
                    "descriptor": {"functional": {"field": name, "_field_note": "documentation", "nested": {"value": True, "_note": "drop"}}},
                })
            return {"result": result}

        async def vocabulary(_port, params):
            self.calls.append(("vocabulary", params))
            if self.vocabulary_error is not None:
                raise self.vocabulary_error
            return {"vocabulary": {"alpha": {"x": "a" * 80}, "beta": {"x": "b" * 80}}}

        async def meaning_query(_port, params):
            self.calls.append(("perception", params))
            relation = any(str(item.get("path", "")).endswith("_memory_id") for item in params.get("filters") or [])
            if relation:
                return {"result": []}
            return {"result": [{"ctx_id": "/root/shop", "name": name, "element_type": "document"} for name in ("past", "past_two")]}

        async def memory_meaning(_port, params):
            self.calls.append(("memory_meaning", params))
            return {"result": [{"element_name": item["element_name"], "ok": True, "descriptor": {"objective": {"memory": {
                "state": "ready", "associated_element_id": [], "meaning": {},
            }}}} for item in params.get("input") or []]}

        async def memory_document(_port, params):
            self.calls.append(("memory_document", params))
            return {"result": [{"name": item["name"], "ok": True, "target": {"kind": "local", "abs": self.memory_paths[item["name"]]}}
                               for item in params.get("items") or []]}

        self.engine.substitute("/root/agentic/memory/read.meaning", schemas)
        self.engine.substitute("/root/vocabulary.query", vocabulary)
        self.engine.substitute("/root/meaning.query", meaning_query)
        self.engine.substitute("/root/shop/read.meaning", memory_meaning)
        self.engine.substitute("/root/shop/read.document", memory_document)

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            self.temporary.cleanup()

    @staticmethod
    def element():
        return {"ctx_id": "/root/shop", "element_kind": "capacity", "name": "order.create"}

    @covers(
        {"id": "morphing:5876bce46090", "description": "A proposed memory situation becomes the cognitive context needed to formulate a qualified memory."},
        {"id": "invariants:c345e033e09c", "description": "No LLM inference is performed."},
        {"id": "invariants:1fa116c2c4cd", "description": "No persistent memory is created."},
        {"id": "invariants:e09bea1994be", "description": "The intended Context and the proposed association elements are explicit."},
        {"id": "invariants:aa5e4dc65cb1", "description": "Existing memories are returned as evocations, through memory.perceive: preparation and automatic evocation share one perception."},
        {"id": "invariants:032af4ff533e", "description": "The existing memory vocabulary is advisory and extensible."},
        {"id": "invariants:03ab218df265", "description": "A bounded vocabulary or list of memories is reported as truncated, never as exhaustive."},
        {"id": "invariants:1db1200dd8bb", "description": "The returned information respects applicable access policies."},
        {"id": "invariants:46a63876cc7c", "description": "The existing memories come from memory.perceive and carry its related_by (agentic_memory section 91); to adapt one, the candidate names it in relations."},
    )
    async def test_preparation_returns_bounded_advisory_context_without_writes_or_inference(self):
        before = self.engine.snapshot()
        result = await self.call({"context": "/root/shop", "elements": [self.element()], "limit": 1, "vocabulary_bytes": 100})
        self.assertEqual((result["context"], result["elements"]), ("/root/shop", [self.element()]))
        self.assertEqual(result["prompt"], "QUALIFY MEMORY")
        self.assertEqual(result["schema"], {"field": "memory_candidate", "nested": {"value": True}})
        self.assertEqual(set(result["referenced_schemas"]), {"element_ref", "memory_relation"})
        self.assertTrue(result["vocabulary_truncated"])
        self.assertTrue(result["truncated"])
        self.assertEqual(result["memories"][0]["related_by"], [])
        self.assertEqual(result["unavailable"], [])
        self.assertEqual(result["memorize"], {"ref": "/root/agentic/memory/memory.memorize", "target_type": "user"})
        self.assertEqual(self.engine.snapshot(), before)
        self.assertIn("perception", [name for name, _ in self.calls])
        self.assertIn("schemas", [name for name, _ in self.calls])
        self.assertIn("vocabulary", [name for name, _ in self.calls])
        self.assertTrue(any(item.get("kind") == "wrapper_local_forward" and item.get("capacity_ref") == "/root/agentic/memory/memory.perceive"
                            for item in self.engine.observations))
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/llm/infer", called)

    @covers({"id": "invariants:a468726f162c", "description": "An empty memory is a normal situation: path_not_found on the memory vocabulary gives an empty vocabulary, not an error; any other error of the vocabulary is reported in unavailable."})
    async def test_absent_or_unavailable_vocabulary_is_explicit_and_nonfatal(self):
        self.vocabulary_error = FakeEngineError("not_found", "none", {"reason": "path_not_found"})
        empty = await self.call({"context": "/root/shop", "elements": []})
        self.assertEqual((empty["vocabulary"], empty["vocabulary_truncated"], empty["unavailable"]), ({}, False, []))
        self.vocabulary_error = FakeEngineError("unavailable", "index down", {"reason": "index_unavailable"})
        unavailable = await self.call({"context": "/root/shop", "elements": []})
        self.assertIn({"kind": "vocabulary", "reason": "index_unavailable"}, unavailable["unavailable"])

    @covers(
        {"id": "invariants:b0b49bd1510a", "description": "The perception, the disposition, the schemas and the vocabulary are all asked and awaited, whatever the others answer: nothing keeps running after the answer, and a failure is the first in that order, whatever the order in which they end."},
        {"id": "failure:19d737a8047b", "description": "invalid: context missing or not an absolute canonical path, an element that is not an element_ref of kind capacity or matter."},
        {"id": "failure:a82011816289", "description": "not_found: the disposition Matter or the memory_candidate Schema is missing (configuration of the instance)."},
    )
    async def test_all_sources_are_attempted_and_configuration_or_input_failures_are_typed(self):
        invalid = await self.response({"context": "shop", "elements": []})
        self.assertEqual((invalid["status"], invalid["error"]["code"]), ("error", "invalid"))
        self.engine.matters.pop(("/root/agentic/prompt", "memory_memorize"))
        self.calls.clear()
        missing = await self.response({"context": "/root/shop", "elements": [self.element()]})
        self.assertEqual((missing["status"], missing["error"]["code"]), ("error", "not_found"))
        names = [name for name, _ in self.calls]
        self.assertIn("perception", names)
        self.assertIn("schemas", names)
        self.assertIn("vocabulary", names)
