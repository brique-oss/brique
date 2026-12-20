from __future__ import annotations

import json
import tempfile
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class RequirementEmitMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/requirement/requirement.emit'

    @covers({"id": "failure:954a44ebe2d1", "description": "invalid: the candidate does not conform to requirement_candidate (missing, empty or mistyped property, invalid id, expected_results empty, an association that is not an element_ref of an admitted kind, semantic that is not a nested object of short values)."}, capacity="/root/agentic/requirement/requirement.emit")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class RequirementEmitContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/requirement/requirement.emit"
    CONTEXT = "/root/agentic"
    ACTIVATE = {"ctx_id": "/root/agentic/runtime", "element_kind": "capacity", "name": "pilot.activate"}

    async def configure_experiment(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="brique-requirement-emit-")
        self.directory = Path(self.temporary.name)
        self.records = {}
        self.calls = []
        self.refused_contexts = set()
        self.patch_failures = 0
        self.index_misses = 0

        async def create(port, params):
            self.calls.append((f"{port.context}/edit.create", params))
            if port.context == "/root/nowhere":
                raise FakeEngineError("unavailable", "context unreachable", {"reason": "context_unreachable"})
            if port.context in self.refused_contexts:
                raise FakeEngineError("refused", "not authorized", {"reason": "capability_denied"})
            item = (params.get("items") or [{}])[0]
            key = (port.context, item.get("name"))
            if key in self.records:
                return {"result": [{"ok": False, "name": key[1], "error": {"code": "conflict", "message": "exists", "details": {"reason": "exists"}}}]}
            descriptor = json.loads(item["content_json"])
            path = self.directory / f"{port.context.strip('/').replace('/', '_')}_{key[1]}.requirement"
            path.write_text("", encoding="utf-8")
            self.records[key] = {"descriptor": descriptor, "path": str(path)}
            return {"result": [{"ok": True, "name": key[1], "type": "document"}]}

        async def meaning(port, params):
            self.calls.append((f"{port.context}/read.meaning", params))
            result = []
            for item in params.get("input") or []:
                record = self.records.get((port.context, item["element_name"]))
                if record is None:
                    result.append({"element_name": item["element_name"], "ok": False, "error": {"code": "not_found"}})
                else:
                    result.append({"element_name": item["element_name"], "ok": True,
                                   "descriptor": {"objective": record["descriptor"].get("objective")}})
            return {"result": result}

        async def document(port, params):
            self.calls.append((f"{port.context}/read.document", params))
            result = []
            for item in params.get("items") or []:
                record = self.records.get((port.context, item["name"]))
                result.append({"name": item["name"], "ok": bool(record), **({"target": {"kind": "local", "abs": record["path"]}} if record else {"error": {"code": "not_found"}})})
            return {"result": result}

        async def patch(port, params):
            self.calls.append((f"{port.context}/edit.patch_meaning", params))
            item = (params.get("items") or [{}])[0]
            if self.patch_failures:
                self.patch_failures -= 1
                return {"result": [{"ok": False, "name": item.get("name"), "error": {"code": "unavailable", "message": "busy"}}]}
            self.records[(port.context, item["name"])]["descriptor"]["objective"]["requirement"]["state"] = "ready"
            return {"result": [{"ok": True, "name": item["name"], "type": "document"}]}

        async def query(_port, params):
            self.calls.append(("/root/meaning.query", params))
            name = next((f["value"] for f in params.get("filters") or [] if f.get("path") == "objective.name"), "")
            record = self.records.get((params.get("ctx_id"), name))
            if self.index_misses > 0:
                self.index_misses -= 1
                return {"result": []}
            ready = isinstance(record, dict) and record["descriptor"].get("objective", {}).get("requirement", {}).get("state") == "ready"
            return {"result": [{"ctx_id": params.get("ctx_id"), "name": name, "element_type": "document"}] if ready else []}

        for context in (self.CONTEXT, "/root/nowhere"):
            self.engine.substitute(f"{context}/edit.create", create)
            self.engine.substitute(f"{context}/read.meaning", meaning)
            self.engine.substitute(f"{context}/read.document", document)
            self.engine.substitute(f"{context}/edit.patch_meaning", patch)
        self.engine.substitute("/root/meaning.query", query)

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            self.temporary.cleanup()

    @classmethod
    def candidate(cls, **overrides):
        value = {"id": "constraint_missing", "context": cls.CONTEXT, "evocation": "No formal solver is available.",
                 "description": "Pilots cannot delegate explicit constraint satisfaction.",
                 "requirement": {"situation": "Planning has simultaneous constraints.", "need": "A constraint solver.",
                                 "purpose": "Improve planning reliability.", "constraints": ["Configurable"],
                                 "expected_results": ["Distinguish satisfiable and unsatisfiable"]},
                 "associations": [cls.ACTIVATE], "semantic": {"cognition": {"reasoning": {"method": "constraint_resolution"}}}}
        value.update(overrides)
        return value

    @covers(
        {"id": "morphing:4b65ddbe53e7", "description": "An expressed need becomes one situated, associated, open and discoverable Requirement Document."},
        {"id": "invariants:795b11a23d4f", "description": "One emission corresponds to one Document; the Document belongs to exactly one Context, candidate.context."},
        {"id": "invariants:c86b8aa78499", "description": "The identity (id), the expressions, the need, the associations and the meanings are supplied by the pilot; requirement.emit performs no LLM inference, adds no meaning of its own and never activates an architect."},
        {"id": "invariants:e5f1be731c84", "description": "The architectural fields (brique, objective.requirement.state, status, associated_element_id, candidate_hash) are built by requirement.emit, never taken from the candidate."},
        {"id": "invariants:d2fa96295efa", "description": "The meanings are written under objective.requirement.meaning, never under objective.cognition: a missing resource is never advertised as available."},
        {"id": "invariants:0751141cd61b", "description": "No intermediate persistent Matter is created."},
        {"id": "invariants:8d912ae04145", "description": "The associated elements are never modified: the reverse search goes through meaning.query on objective.requirement.associated_element_id."},
        {"id": "invariants:f001e108e39c", "description": "Recording a need grants no authority to realise it."},
        {"id": "success:94170d2c0c26", "description": "The Requirement Document exists in candidate.context, its substance holds the need as expressed, objective.requirement.state is ready, its status is open and meaning.query finds it by Context, association and meaning."},
    )
    async def test_candidate_becomes_one_open_ready_requirement_without_hidden_authority(self):
        candidate = self.candidate(state="forged", status="satisfied", associated_element_id=["forged"], brique={"kind": "matter"})
        before = self.engine.snapshot()
        result = await self.call({"candidate": candidate})
        reference = {"ctx_id": self.CONTEXT, "element_kind": "document", "name": "constraint_missing"}
        self.assertEqual(result, {"requirement": reference, "state": "ready", "status": "open", "created": True, "indexed": True})
        record = self.records[(self.CONTEXT, "constraint_missing")]
        descriptor = record["descriptor"]
        branch = descriptor["objective"]["requirement"]
        self.assertEqual(descriptor["brique"], {"kind": "document", "file": "document/constraint_missing.requirement", "ref": ""})
        self.assertEqual(branch["status"], "open")
        self.assertEqual(branch["state"], "ready")
        self.assertEqual(branch["associated_element_id"], ["ctx:/root/agentic/runtime:capacity:pilot.activate"])
        self.assertEqual(branch["meaning"], candidate["semantic"])
        self.assertNotIn("cognition", descriptor["objective"])
        self.assertEqual(json.loads(Path(record["path"]).read_text()), {key: candidate[key] for key in ("evocation", "description", "requirement")})
        self.assertEqual(self.engine.snapshot(), before)
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/llm/infer", called)
        self.assertFalse(any("architect" in ref for ref in called))
        self.assertFalse(any(item.get("kind", "").startswith("matter_") for item in self.engine.observations))

    @covers(
        {"id": "invariants:f8e884f83824", "description": "An existing different Requirement is never overwritten: the same id with another candidate_hash is a conflict."},
        {"id": "invariants:4eb9995ccc32", "description": "The same candidate again is idempotent: a pending Document of the same candidate_hash is resumed, a ready one is confirmed (created false), and its substance is restored when the file is missing, empty or no longer this Requirement."},
        {"id": "invariants:6648badb0a0b", "description": "A retry never reopens a Requirement: a satisfied or obsolete one is confirmed with its status, its resolution untouched."},
        {"id": "failure:8803a9618873", "description": "conflict: a Requirement of the same id exists in candidate.context with another candidate_hash, or a Document of that name that is not a Requirement."},
        {"id": "failure:76604d8dc7ca", "description": "A failure after the creation leaves a pending Document: it is never perceived nor read, and the same candidate resumes it."},
    )
    async def test_pending_resume_restoration_terminal_retry_and_conflicts(self):
        candidate = self.candidate()
        self.patch_failures = 1
        failed = await self.response({"candidate": candidate})
        self.assertEqual((failed["status"], failed["error"]["code"]), ("error", "unavailable"))
        record = self.records[(self.CONTEXT, "constraint_missing")]
        self.assertEqual(record["descriptor"]["objective"]["requirement"]["state"], "pending")
        resumed = await self.call({"candidate": candidate})
        self.assertEqual((resumed["created"], resumed["state"]), (False, "ready"))
        Path(record["path"]).write_text("{broken", encoding="utf-8")
        await self.call({"candidate": candidate})
        self.assertEqual(json.loads(Path(record["path"]).read_text())["requirement"], candidate["requirement"])
        branch = record["descriptor"]["objective"]["requirement"]
        branch.update(status="satisfied", resolution={"description": "done", "resolved_element_id": []})
        terminal = await self.call({"candidate": candidate})
        self.assertEqual((terminal["status"], terminal["created"]), ("satisfied", False))
        self.assertEqual(branch["resolution"]["description"], "done")
        different = await self.response({"candidate": self.candidate(requirement={**candidate["requirement"], "need": "another"})})
        self.assertEqual((different["status"], different["error"]["code"]), ("error", "conflict"))
        plain_path = self.directory / "plain.requirement"
        plain_path.write_text("plain", encoding="utf-8")
        self.records[(self.CONTEXT, "plain")] = {"descriptor": {"objective": {"name": "plain"}}, "path": str(plain_path)}
        plain = await self.response({"candidate": self.candidate(id="plain")})
        self.assertEqual((plain["status"], plain["error"]["code"]), ("error", "conflict"))

    @covers({"id": "invariants:9e8fb57bfa00", "description": "The Requirement is reported ready only when its substance is written and valid and meaning.query finds the Document ready within a bounded wait (the projection is refreshed by the instance after an edit); meaning.update is never required."})
    async def test_projection_is_awaited_without_forcing_meaning_update(self):
        self.index_misses = 2
        result = await self.call({"candidate": self.candidate()})
        self.assertEqual((result["state"], result["indexed"]), ("ready", True))
        self.assertEqual(len([1 for name, _ in self.calls if name == "/root/meaning.query"]), 3)
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertFalse(any(ref.endswith("/meaning.update") for ref in called))

    @covers(
        {"id": "invariants:76e09c18ad13", "description": "The Context written must be allowed to the caller: for a pilot, its policy (allowed and forbidden contexts) is applied to candidate.context by agentic_core before the intention leaves, exactly as to a target; the engine's own rights then apply to the reflexive calls."},
        {"id": "failure:954a44ebe2d1", "description": "invalid: the candidate does not conform to requirement_candidate (missing, empty or mistyped property, invalid id, expected_results empty, an association that is not an element_ref of an admitted kind, semantic that is not a nested object of short values)."},
        {"id": "failure:508946a918ff", "description": "not_found: candidate.context is not a Context of the instance."},
        {"id": "failure:7374e911d573", "description": "refused: the policy of the pilot forbids writing in candidate.context, or the caller may not create a Document there."},
    )
    async def test_candidate_validation_context_and_rights_failures_are_typed(self):
        malformed = (None, self.candidate(id="Bad/Name"), self.candidate(evocation=""),
                     self.candidate(requirement={**self.candidate()["requirement"], "expected_results": []}),
                     self.candidate(associations=[{"ctx_id": "/root", "element_kind": "context", "name": "x"}]),
                     self.candidate(semantic={"bad": "x" * 121}))
        for candidate in malformed:
            answer = await self.response({"candidate": candidate})
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "invalid"))
        unknown = await self.response({"candidate": self.candidate(context="/root/nowhere")})
        self.assertEqual((unknown["status"], unknown["error"]["code"]), ("error", "not_found"))
        self.refused_contexts.add(self.CONTEXT)
        refused = await self.response({"candidate": self.candidate()})
        self.assertEqual((refused["status"], refused["error"]["code"], refused["error"]["details"]["reason"]), ("error", "refused", "capability_denied"))
