from __future__ import annotations

import json
import tempfile
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class RequirementPrepareMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/requirement/requirement.prepare'

    @covers({"id": "failure:7b768e545f2b", "description": "invalid: context missing or not an absolute canonical path, an element that is not an element_ref of an admitted kind (capacity, matter, document, schema, structure)."}, capacity="/root/agentic/requirement/requirement.prepare")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class RequirementPrepareContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/requirement/requirement.prepare"

    async def configure_experiment(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="brique-requirement-prepare-")
        directory = Path(self.temporary.name)
        prompt_descriptor = {"objective": {"name": "requirement_emit", "type": "prompt"}, "functional": {"format": "text"},
                             "brique": {"substance_mode": "brique", "substance_type": "text"}}
        await self.port.matter_create("requirement_emit", prompt_descriptor, "FORMULATE REQUIREMENT", context="/root/agentic/prompt")
        self.calls = []
        self.vocabulary_error = None
        self.paths = {}
        for name in ("need_one", "need_two"):
            path = directory / f"{name}.requirement"
            path.write_text(json.dumps({"evocation": f"{name} evocation", "description": name, "requirement": {
                "situation": "s", "need": "n", "purpose": "p", "constraints": [], "expected_results": ["r"],
            }}), encoding="utf-8")
            self.paths[name] = str(path)

        async def schemas(_port, params):
            self.calls.append(("schemas", params))
            return {"result": [{"element_name": item["element_name"], "ok": True, "descriptor": {"functional": {
                "field": item["element_name"], "_comment": "drop", "nested": {"kept": True, "_note": "drop"},
            }}} for item in params.get("input") or []]}

        async def vocabulary(_port, params):
            self.calls.append(("vocabulary", params))
            if self.vocabulary_error is not None:
                raise self.vocabulary_error
            return {"vocabulary": {"reasoning": {"method": "constraint"}, "domain": {"name": "x" * 100}}}

        async def query(_port, params):
            self.calls.append(("perception", params))
            return {"result": [{"ctx_id": "/root/shop", "name": name, "element_type": "document"} for name in ("need_one", "need_two")]}

        async def objectives(_port, params):
            self.calls.append(("objectives", params))
            return {"result": [{"element_name": item["element_name"], "ok": True, "descriptor": {"objective": {"requirement": {
                "state": "ready", "status": "open", "meaning": {}, "associated_element_id": [],
            }}}} for item in params.get("input") or []]}

        async def documents(_port, params):
            self.calls.append(("documents", params))
            return {"result": [{"name": item["name"], "ok": True, "target": {"kind": "local", "abs": self.paths[item["name"]]}}
                               for item in params.get("items") or []]}

        self.engine.substitute("/root/agentic/requirement/read.meaning", schemas)
        self.engine.substitute("/root/vocabulary.query", vocabulary)
        self.engine.substitute("/root/meaning.query", query)
        self.engine.substitute("/root/shop/read.meaning", objectives)
        self.engine.substitute("/root/shop/read.document", documents)

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            self.temporary.cleanup()

    @staticmethod
    def element():
        return {"ctx_id": "/root/shop", "element_kind": "capacity", "name": "constraint.solve"}

    @covers(
        {"id": "morphing:f1fa07d0d1cd", "description": "A proposed situation of need becomes the cognitive context needed to formulate a Requirement."},
        {"id": "invariants:c345e033e09c", "description": "No LLM inference is performed."},
        {"id": "invariants:597b549f38ea", "description": "No persistent Requirement is created."},
        {"id": "invariants:77258467d259", "description": "The intended Context and the proposed associated elements are explicit."},
        {"id": "invariants:8b2ae536e283", "description": "Existing Requirements are returned as evocations, through requirement.perceive with status open: preparation and perception share one perception."},
        {"id": "invariants:526398a17726", "description": "The requirement vocabulary is advisory and extensible; the cognition vocabulary is not repeated (the pilot receives it when it starts)."},
        {"id": "invariants:98a5a485b284", "description": "A bounded vocabulary or list of Requirements is reported as truncated, never as exhaustive."},
        {"id": "invariants:1db1200dd8bb", "description": "The returned information respects applicable access policies."},
    )
    async def test_preparation_composes_real_perception_and_bounded_advisory_sources(self):
        before = self.engine.snapshot()
        result = await self.call({"context": "/root/shop", "elements": [self.element()], "limit": 1, "vocabulary_bytes": 80})
        self.assertEqual((result["context"], result["elements"]), ("/root/shop", [self.element()]))
        self.assertEqual(result["prompt"], "FORMULATE REQUIREMENT")
        self.assertEqual(result["schema"], {"field": "requirement_candidate", "nested": {"kept": True}})
        self.assertEqual(result["referenced_schemas"], {"element_ref": {"field": "element_ref", "nested": {"kept": True}}})
        self.assertTrue(result["vocabulary_truncated"])
        self.assertTrue(result["truncated"])
        self.assertEqual(len(result["requirements"]), 1)
        self.assertEqual(result["requirements"][0]["evocation"], "need_one evocation")
        self.assertEqual(result["emit"], {"ref": "/root/agentic/requirement/requirement.emit", "target_type": "user"})
        self.assertEqual(self.engine.snapshot(), before)
        self.assertTrue(any(item.get("kind") == "wrapper_local_forward" and item.get("capacity_ref") == "/root/agentic/requirement/requirement.perceive"
                            for item in self.engine.observations))
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/llm/infer", called)

    @covers({"id": "invariants:d7caa0fbefcf", "description": "An empty requirement vocabulary is a normal situation: path_not_found gives an empty vocabulary, not an error; any other error of the vocabulary is reported in unavailable."})
    async def test_empty_and_unavailable_vocabulary_are_distinguished(self):
        self.vocabulary_error = FakeEngineError("not_found", "none", {"reason": "path_not_found"})
        empty = await self.call({"context": "/root/shop", "elements": [], "limit": 1})
        self.assertEqual((empty["vocabulary"], empty["vocabulary_truncated"]), ({}, False))
        self.vocabulary_error = FakeEngineError("unavailable", "index down", {"reason": "index_unavailable"})
        unavailable = await self.call({"context": "/root/shop", "elements": [], "limit": 1})
        self.assertIn({"kind": "vocabulary", "reason": "index_unavailable"}, unavailable["unavailable"])

    @covers(
        {"id": "failure:7b768e545f2b", "description": "invalid: context missing or not an absolute canonical path, an element that is not an element_ref of an admitted kind (capacity, matter, document, schema, structure)."},
        {"id": "failure:964e743881b1", "description": "not_found: the disposition Matter or the requirement_candidate Schema is missing (configuration of the instance)."},
    )
    async def test_invalid_input_and_missing_configuration_are_typed(self):
        invalid = await self.response({"context": "shop", "elements": []})
        self.assertEqual((invalid["status"], invalid["error"]["code"]), ("error", "invalid"))
        self.engine.matters.pop(("/root/agentic/prompt", "requirement_emit"))
        self.calls.clear()
        missing = await self.response({"context": "/root/shop", "elements": [self.element()], "limit": 1})
        self.assertEqual((missing["status"], missing["error"]["code"]), ("error", "not_found"))
        names = [name for name, _ in self.calls]
        self.assertIn("perception", names)
        self.assertIn("schemas", names)
        self.assertIn("vocabulary", names)
