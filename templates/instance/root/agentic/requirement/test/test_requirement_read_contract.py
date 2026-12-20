from __future__ import annotations

import json
import tempfile
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class RequirementReadMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/requirement/requirement.read'

    @covers({"id": "failure:67ad9f8a184b", "description": "Fails with invalid when requirements is absent or empty, an entry is not an element_ref of kind document, or depth is not evocation, description or full."}, capacity="/root/agentic/requirement/requirement.read")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class RequirementReadContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/requirement/requirement.read"
    CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="brique-requirement-read-")
        directory = Path(self.temporary.name)
        self.substances = {
            "one": {"evocation": "one need", "description": "one description", "requirement": {"situation": "s", "need": "n", "purpose": "p", "constraints": [], "expected_results": ["r"]}},
            "two": {"evocation": "two need", "description": "two description", "requirement": {"situation": "s2", "need": "n2", "purpose": "p2", "constraints": ["c"], "expected_results": ["r2"]}},
        }
        self.paths = {}
        for name, substance in self.substances.items():
            path = directory / f"{name}.requirement"
            path.write_text(json.dumps(substance), encoding="utf-8")
            self.paths[name] = str(path)
        self.branches = {
            "one": {"state": "ready", "status": "open", "meaning": {"reasoning": "constraint"},
                    "associated_element_id": ["ctx:/root/agentic/runtime:capacity:pilot.activate"]},
            "two": {"state": "ready", "status": "satisfied", "meaning": {}, "associated_element_id": [],
                    "resolution": {"description": "implemented", "resolved_element_id": ["ctx:/root/shop:capacity:constraint.solve"]}},
            "pending": {"state": "pending", "status": "open"},
            "plain": None,
        }
        self.calls = []

        async def read_meaning(port, params):
            self.calls.append((f"{port.context}/read.meaning", params))
            result = []
            for item in params.get("input") or []:
                name = item["element_name"]
                if name not in self.branches:
                    result.append({"element_name": name, "ok": False, "error": {"code": "not_found"}})
                else:
                    objective = {"name": name}
                    if self.branches[name] is not None:
                        objective["requirement"] = self.branches[name]
                    result.append({"element_name": name, "ok": True, "descriptor": {"objective": objective}})
            return {"result": result}

        async def read_document(port, params):
            self.calls.append((f"{port.context}/read.document", params))
            result = []
            for item in params.get("items") or []:
                path = self.paths.get(item["name"])
                result.append({"name": item["name"], "ok": bool(path), **({"target": {"kind": "local", "abs": path}} if path else {"error": {"code": "not_found"}})})
            return {"result": result}

        async def unreachable(_port, _params):
            raise FakeEngineError("unavailable", "context unreachable", {"reason": "context_unreachable"})

        self.engine.substitute(f"{self.CONTEXT}/read.meaning", read_meaning)
        self.engine.substitute(f"{self.CONTEXT}/read.document", read_document)
        self.engine.substitute("/root/nowhere/read.meaning", unreachable)

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            self.temporary.cleanup()

    @staticmethod
    def ref(name, context=CONTEXT):
        return {"ctx_id": context, "element_kind": "document", "name": name}

    @covers(
        {"id": "morphing:09b149acfc0a", "description": "Requirement references and a requested depth become the corresponding stored contents and statuses."},
        {"id": "invariants:ac7788d34f3d", "description": "Only Requirement Documents are read: a Document whose descriptor has no objective.requirement branch is answered not_a_requirement."},
        {"id": "invariants:613accabf759", "description": "A Requirement whose objective.requirement.state is not ready is never returned: answered not_ready. A ready Requirement is read whatever its status."},
        {"id": "invariants:54cc019c74c4", "description": "The substance is the file named by brique.file, resolved through read.document from the architectural identity; never a path built from a string."},
        {"id": "invariants:ff8b5c53b992", "description": "The content returned is the stored value, unchanged: no summary, completion or reformulation is substituted for it; the metadata of full are copied from the descriptor read in the same call."},
        {"id": "invariants:0a5715c1ee77", "description": "Only the requested depth is returned."},
        {"id": "invariants:aff307d3902b", "description": "No persistent write, no LLM inference."},
        {"id": "invariants:d2309175d3c6", "description": "A failure concerning one Requirement is reported in its own entry; the others are still returned (batch contract)."},
        {"id": "invariants:98d48bd3bf78", "description": "Only what the caller may read is returned: the reflexive reads run with the rights of the caller's route, never wider."},
        {"id": "failure:67ad9f8a184b", "description": "Fails with invalid when requirements is absent or empty, an entry is not an element_ref of kind document, or depth is not evocation, description or full."},
    )
    async def test_batch_reads_exact_depth_status_and_isolates_failures(self):
        before = self.engine.snapshot()
        result = await self.call({"requirements": [self.ref("one"), self.ref("pending"), self.ref("plain"), self.ref("missing"), self.ref("two"), self.ref("x", "/root/nowhere")], "depth": "full"})
        self.assertEqual(result["total"], 6)
        one = result["results"][0]
        self.assertTrue(one["ok"])
        self.assertEqual(one["status"], "open")
        self.assertEqual(one["content"], {**self.substances["one"], "semantic": {"reasoning": "constraint"},
                                          "associated_element_id": ["ctx:/root/agentic/runtime:capacity:pilot.activate"]})
        self.assertEqual([item["error"]["reason"] for item in result["results"][1:4]], ["not_ready", "not_a_requirement", "not_found"])
        two = result["results"][4]
        self.assertEqual((two["status"], two["content"]["resolution"]["description"]), ("satisfied", "implemented"))
        self.assertEqual(result["results"][5]["error"]["reason"], "context_unreachable")
        shallow = await self.call({"requirements": [self.ref("one")], "depth": "description"})
        self.assertEqual(shallow["results"][0]["content"], "one description")
        self.assertEqual(self.engine.snapshot(), before)
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/llm/infer", called)
        self.assertFalse(any(ref.endswith(("/edit.create", "/edit.patch_meaning", "/meaning.update")) for ref in called))
        invalid = await self.response({"requirements": [self.ref("one")], "depth": "summary"})
        self.assertEqual((invalid["status"], invalid["error"]["code"]), ("error", "invalid"))
