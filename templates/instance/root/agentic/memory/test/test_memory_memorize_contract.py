from __future__ import annotations

import json
import tempfile
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class MemoryMemorizeMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/memory/memory.memorize'

    @covers({"id": "failure:93cc23c9e9ad", "description": "invalid: the candidate does not conform to memory_candidate (missing or mistyped property, invalid id, association that is not an element_ref of kind capacity or matter, semantic that is not a nested object of short values)."}, capacity="/root/agentic/memory/memory.memorize")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class MemoryMemorizeContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/memory/memory.memorize"
    CONTEXT = "/root/shop/orders"
    PUBLISH = {"ctx_id": "/root/shop", "element_kind": "capacity", "name": "order.publish"}
    SETTINGS = {"ctx_id": "/root/billing", "element_kind": "matter", "name": "billing_settings"}

    async def configure_experiment(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="brique-memory-memorize-")
        self.directory = Path(self.temporary.name)
        self.records = {}
        self.calls = []
        self.refused_contexts = set()
        self.unreachable_contexts = {"/root/nowhere"}
        self.patch_failures = 0
        self.index_visible = True
        self.index_misses = 0

        async def edit_create(port, params):
            self.calls.append((f"{port.context}/edit.create", params))
            if port.context in self.unreachable_contexts:
                raise FakeEngineError("unavailable", "delivery target is unreachable", {"reason": "context_unreachable"})
            if port.context in self.refused_contexts:
                raise FakeEngineError("refused", "not authorized", {"reason": "capability_denied"})
            item = (params.get("items") or [{}])[0]
            key = (port.context, item.get("name"))
            if key in self.records:
                return {"result": [{"ok": False, "name": key[1], "error": {"code": "conflict", "message": "exists", "details": {"reason": "exists"}}}]}
            descriptor = json.loads(item["content_json"])
            path = self.directory / f"{port.context.strip('/').replace('/', '_')}_{key[1]}.memory"
            path.write_text("", encoding="utf-8")
            self.records[key] = {"descriptor": descriptor, "path": str(path)}
            return {"result": [{"ok": True, "name": key[1], "type": "document"}]}

        async def read_meaning(port, params):
            self.calls.append((f"{port.context}/read.meaning", params))
            result = []
            for item in params.get("input") or []:
                key = (port.context, item["element_name"])
                record = self.records.get(key)
                if record is None:
                    result.append({"element_name": key[1], "ok": False, "error": {"code": "not_found"}})
                else:
                    result.append({"element_name": key[1], "ok": True, "descriptor": {"objective": record["descriptor"].get("objective")}})
            return {"result": result}

        async def read_document(port, params):
            self.calls.append((f"{port.context}/read.document", params))
            result = []
            for item in params.get("items") or []:
                key = (port.context, item["name"])
                record = self.records.get(key)
                if record is None:
                    result.append({"name": key[1], "ok": False, "error": {"code": "not_found"}})
                else:
                    result.append({"name": key[1], "ok": True, "target": {"kind": "local", "abs": record["path"]}})
            return {"result": result}

        async def edit_patch(port, params):
            self.calls.append((f"{port.context}/edit.patch_meaning", params))
            item = (params.get("items") or [{}])[0]
            if self.patch_failures:
                self.patch_failures -= 1
                return {"result": [{"ok": False, "name": item.get("name"), "error": {"code": "unavailable", "message": "projection busy"}}]}
            record = self.records[(port.context, item["name"])]
            record["descriptor"]["objective"]["memory"]["state"] = "ready"
            return {"result": [{"ok": True, "name": item["name"], "type": "document"}]}

        async def meaning_query(_port, params):
            self.calls.append(("/root/meaning.query", params))
            rows = []
            for (context, name), record in sorted(self.records.items()):
                if context != params.get("ctx_id") or record["descriptor"].get("objective", {}).get("memory", {}).get("state") != "ready":
                    continue
                wanted = next((f.get("value") for f in params.get("filters") or [] if f.get("path") == "objective.name"), None)
                if wanted == name and self.index_visible and self.index_misses <= 0:
                    rows.append({"ctx_id": context, "name": name, "element_type": "document"})
                elif wanted == name and self.index_misses > 0:
                    self.index_misses -= 1
            return {"result": rows}

        for context in (self.CONTEXT, "/root/archive", "/root/nowhere"):
            self.engine.substitute(f"{context}/edit.create", edit_create)
            self.engine.substitute(f"{context}/read.meaning", read_meaning)
            self.engine.substitute(f"{context}/read.document", read_document)
            self.engine.substitute(f"{context}/edit.patch_meaning", edit_patch)
        self.engine.substitute("/root/meaning.query", meaning_query)

        old = self.candidate(id="old_lesson", associations=[])
        old_descriptor = {
            "brique": {"kind": "document", "file": "document/old_lesson.memory", "ref": ""},
            "objective": {"name": "old_lesson", "description": old["evocation"], "memory": {
                "state": "ready", "associated_element_id": [], "candidate_hash": "old", "meaning": old["semantic"],
            }},
            "functional": {"content_kind": "json", "source_kind": "local", "mime_type": "application/json"}, "subjective": {},
        }
        old_path = self.directory / "old_lesson.memory"
        old_path.write_text(json.dumps({key: old[key] for key in ("evocation", "description", "experience")}), encoding="utf-8")
        self.records[(self.CONTEXT, "old_lesson")] = {"descriptor": old_descriptor, "path": str(old_path)}

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            self.temporary.cleanup()

    @classmethod
    def candidate(cls, **overrides):
        value = {
            "id": "timeout_unit", "context": cls.CONTEXT,
            "evocation": "A timeout in seconds made publication fail.",
            "description": "The caller supplied seconds where milliseconds were expected.",
            "experience": "The value 30 failed; converting it to 30000 succeeded.",
            "associations": [cls.PUBLISH, cls.SETTINGS],
            "semantic": {"execution": {"failure": "unit_mismatch", "resolution": "parameter_conversion"}},
        }
        value.update(overrides)
        return value

    @staticmethod
    def relation(name="old_lesson", kind="revises"):
        return {"memory": {"ctx_id": "/root/shop/orders", "element_kind": "document", "name": name}, "kind": kind}

    @covers(
        {"id": "morphing:bb1b69a51b8a", "description": "A qualified experience becomes one situated, associated and discoverable memory Document."},
        {"id": "invariants:c0e3314853c9", "description": "One memorisation corresponds to one Document; the Document belongs to exactly one Context, candidate.context."},
        {"id": "invariants:57791cfc499b", "description": "The identity (id), the three depths, the associations and the meanings are supplied by the pilot; memory.memorize performs no LLM inference and adds no meaning of its own."},
        {"id": "invariants:e7deedd819d8", "description": "The architectural fields (brique, objective.memory.state, associated_element_id, candidate_hash) are built by memory.memorize, never taken from the candidate."},
        {"id": "invariants:0751141cd61b", "description": "No intermediate persistent Matter is created."},
        {"id": "invariants:130ed1fb270b", "description": "The associated elements are never modified: the reverse search goes through meaning.query on objective.memory.associated_element_id."},
        {"id": "invariants:2d69417f22ce", "description": "Relations (agentic_memory section 91): each names an existing ready memory the caller can read, once, never the memory itself, at most 16; they are turned into revises_memory_id, complements_memory_id and contradicts_memory_id of the descriptor (engine identities, never built by the LLM)."},
        {"id": "invariants:4b6f44d6f758", "description": "A related memory is never modified: the relation is carried by the new memory only, and the reverse search goes through meaning.query on the three lists."},
        {"id": "success:e47a76fc5f54", "description": "The memory Document exists in candidate.context, its substance holds the three depths, objective.memory.state is ready and meaning.query finds it by Context, association and meaning."},
    )
    async def test_candidate_becomes_one_ready_memory_with_relations_and_no_hidden_effect(self):
        candidate = self.candidate(relations=[self.relation()], state="forged", associated_element_id=["forged"], brique={"kind": "matter"})
        old_before = json.dumps(self.records[(self.CONTEXT, "old_lesson")], sort_keys=True)
        before = self.engine.snapshot()
        result = await self.call({"candidate": candidate})
        self.assertEqual(result, {"memory": {"ctx_id": self.CONTEXT, "element_kind": "document", "name": "timeout_unit"}, "state": "ready", "created": True, "indexed": True})
        self.assertEqual(set(self.records), {(self.CONTEXT, "old_lesson"), (self.CONTEXT, "timeout_unit")})
        record = self.records[(self.CONTEXT, "timeout_unit")]
        branch = record["descriptor"]["objective"]["memory"]
        self.assertEqual(record["descriptor"]["brique"], {"kind": "document", "file": "document/timeout_unit.memory", "ref": ""})
        self.assertEqual(branch["state"], "ready")
        self.assertEqual(branch["associated_element_id"], ["ctx:/root/billing:matter:billing_settings", "ctx:/root/shop:capacity:order.publish"])
        self.assertEqual(branch["meaning"], candidate["semantic"])
        self.assertEqual(branch["revises_memory_id"], ["ctx:/root/shop/orders:document:old_lesson"])
        self.assertEqual(len(branch["candidate_hash"]), 64)
        self.assertEqual(json.loads(Path(record["path"]).read_text()), {key: candidate[key] for key in ("evocation", "description", "experience")})
        self.assertEqual(json.dumps(self.records[(self.CONTEXT, "old_lesson")], sort_keys=True), old_before)
        self.assertEqual(self.engine.snapshot(), before)
        observed = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/llm/infer", observed)
        self.assertFalse(any(item.get("kind", "").startswith("matter_") for item in self.engine.observations))

    @covers(
        {"id": "invariants:ec520397c2e8", "description": "An existing different memory is never overwritten: the same id with another candidate_hash is a conflict."},
        {"id": "invariants:d2359c3f7b3b", "description": "The same candidate again is idempotent: a pending Document of the same candidate_hash is resumed, a ready one is confirmed (created false), and its substance is restored when the file is missing, empty or no longer this memory."},
        {"id": "invariants:6ce0ff30b35c", "description": "The relations belong to the candidate: they enter candidate_hash, so the same id with other relations is a conflict."},
        {"id": "failure:3c026568e10f", "description": "conflict: a memory of the same id exists in candidate.context with another candidate_hash, or a Document of that name that is not a memory."},
        {"id": "failure:76604d8dc7ca", "description": "A failure after the creation leaves a pending Document: it is never perceived nor read, and the same candidate resumes it."},
    )
    async def test_idempotence_restoration_conflicts_and_pending_resume(self):
        candidate = self.candidate(relations=[self.relation()])
        self.patch_failures = 1
        failed = await self.response({"candidate": candidate})
        self.assertEqual((failed["status"], failed["error"]["code"]), ("error", "unavailable"))
        record = self.records[(self.CONTEXT, "timeout_unit")]
        self.assertEqual(record["descriptor"]["objective"]["memory"]["state"], "pending")
        resumed = await self.call({"candidate": candidate})
        self.assertEqual((resumed["state"], resumed["created"]), ("ready", False))
        Path(record["path"]).write_text('{"evocation":"broken"', encoding="utf-8")
        restored = await self.call({"candidate": candidate})
        self.assertFalse(restored["created"])
        self.assertEqual(json.loads(Path(record["path"]).read_text())["experience"], candidate["experience"])
        sound = Path(record["path"]).stat().st_mtime_ns
        await self.call({"candidate": candidate})
        self.assertEqual(Path(record["path"]).stat().st_mtime_ns, sound)
        other = await self.response({"candidate": self.candidate(experience="another experience", relations=[self.relation()])})
        self.assertEqual((other["status"], other["error"]["code"]), ("error", "conflict"))
        other_relation = await self.response({"candidate": self.candidate(relations=[self.relation(kind="contradicts")])})
        self.assertEqual((other_relation["status"], other_relation["error"]["code"]), ("error", "conflict"))
        plain_path = self.directory / "plain.memory"
        plain_path.write_text("plain", encoding="utf-8")
        self.records[(self.CONTEXT, "plain")] = {"descriptor": {"objective": {"name": "plain"}}, "path": str(plain_path)}
        plain = await self.response({"candidate": self.candidate(id="plain")})
        self.assertEqual((plain["status"], plain["error"]["code"]), ("error", "conflict"))

    @covers({"id": "invariants:3e08ea35edff", "description": "The memory is reported ready only when its substance is written and valid and meaning.query finds the Document ready within a bounded wait (the projection is refreshed by the instance after an edit)."})
    async def test_projection_is_awaited_before_ready_is_reported(self):
        self.index_misses = 2
        caught_up = await self.call({"candidate": self.candidate()})
        self.assertEqual((caught_up["state"], caught_up["indexed"]), ("ready", True))
        queries = [params for name, params in self.calls if name == "/root/meaning.query"]
        self.assertEqual(len(queries), 3)
        self.assertTrue(all(params["limit"] == 1 for params in queries))

    @covers(
        {"id": "failure:93cc23c9e9ad", "description": "invalid: the candidate does not conform to memory_candidate (missing or mistyped property, invalid id, association that is not an element_ref of kind capacity or matter, semantic that is not a nested object of short values)."},
        {"id": "failure:99b6f07ea262", "description": "invalid: a relation that is not a memory_relation (not an element_ref of kind document, unknown kind), names the memory itself, names a memory twice, or more than 16 relations."},
    )
    async def test_invalid_candidates_and_relations_write_nothing(self):
        bad_candidates = (None, self.candidate(id="Bad/Name"), self.candidate(evocation=""),
                          self.candidate(associations=[{"ctx_id": "/root", "element_kind": "document", "name": "x"}]),
                          self.candidate(semantic={"bad": "x" * 121}), {key: value for key, value in self.candidate().items() if key != "experience"})
        bad_relations = ([self.relation(kind="replaces")], [self.relation(name="timeout_unit")],
                         [self.relation(), self.relation(kind="complements")], [self.relation(name=f"m{i}") for i in range(17)])
        original = set(self.records)
        for candidate in (*bad_candidates, *(self.candidate(relations=relations) for relations in bad_relations)):
            with self.subTest(candidate=str(candidate)[:100]):
                answer = await self.response({"candidate": candidate})
                self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "invalid"))
        self.assertEqual(set(self.records), original)

    @covers(
        {"id": "invariants:76e09c18ad13", "description": "The Context written must be allowed to the caller: for a pilot, its policy (allowed and forbidden contexts) is applied to candidate.context by agentic_core before the intention leaves, exactly as to a target; the engine's own rights then apply to the reflexive calls."},
        {"id": "failure:508946a918ff", "description": "not_found: candidate.context is not a Context of the instance."},
        {"id": "failure:86dc059c0b47", "description": "not_found: a related memory does not exist, is not a memory, is not ready or may not be read by the caller (relation_not_found, with the relation in details): correctable."},
        {"id": "failure:7374e911d573", "description": "refused: the policy of the pilot forbids writing in candidate.context, or the caller may not create a Document there."},
    )
    async def test_context_rights_and_related_memory_failures_are_typed(self):
        unknown = await self.response({"candidate": self.candidate(context="/root/nowhere")})
        self.assertEqual((unknown["status"], unknown["error"]["code"]), ("error", "not_found"))
        self.refused_contexts.add(self.CONTEXT)
        refused = await self.response({"candidate": self.candidate()})
        self.assertEqual((refused["status"], refused["error"]["code"], refused["error"]["details"]["reason"]), ("error", "refused", "capability_denied"))
        self.refused_contexts.clear()
        for name in ("missing", "plain", "pending"):
            if name != "missing":
                path = self.directory / f"{name}.memory"
                path.write_text("{}", encoding="utf-8")
                descriptor = {"objective": {"name": name}}
                if name == "pending":
                    descriptor["objective"]["memory"] = {"state": "pending", "candidate_hash": "x"}
                self.records[(self.CONTEXT, name)] = {"descriptor": descriptor, "path": str(path)}
            answer = await self.response({"candidate": self.candidate(id=f"adapt_{name}", relations=[self.relation(name=name)])})
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "not_found"))
            self.assertEqual(answer["error"]["details"]["problem"], "relation_not_found")
            self.assertEqual(answer["error"]["details"]["relation"]["memory"]["name"], name)
