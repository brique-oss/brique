from __future__ import annotations

import json
import tempfile
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class MemoryReadMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/memory/memory.read'

    @covers({"id": "failure:0e4ecafae998", "description": "Fails with invalid when memories is absent or empty, an entry is not an element_ref of kind document, or depth is not evocation, description or full."}, capacity="/root/agentic/memory/memory.read")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class MemoryReadContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/memory/memory.read"
    CONTEXT = "/root/shop"

    async def configure_experiment(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="brique-memory-contract-")
        directory = Path(self.temporary.name)
        self.substances = {
            "one": {"evocation": "one short", "description": "one description", "experience": "fact one"},
            "two": {"evocation": "two short", "description": "two description", "experience": "fact two"},
            "relating": {"evocation": "newer insight", "description": "newer", "experience": "fact three"},
        }
        self.paths = {}
        for name, value in self.substances.items():
            path = directory / f"{name}.json"
            path.write_text(json.dumps(value, ensure_ascii=False), encoding="utf-8")
            self.paths[name] = str(path)
        target_id = "ctx:/root/shop:document:one"
        self.objectives = {
            "one": {"memory": {"state": "ready", "complements_memory_id": ["ctx:/root/archive:document:old"]}},
            "two": {"memory": {"state": "ready"}},
            "pending": {"memory": {"state": "pending"}},
            "ordinary": {"title": "not memory"},
            "relating": {"memory": {"state": "ready", "revises_memory_id": [target_id]}},
        }
        self.calls = []

        async def read_meaning(port, params):
            self.calls.append((f"{port.context}/read.meaning", params))
            result = []
            for item in params.get("input") or []:
                name = item.get("element_name")
                objective = self.objectives.get(name)
                if objective is None:
                    result.append({"element_name": name, "ok": False, "error": {"code": "not_found"}})
                else:
                    result.append({"element_name": name, "ok": True, "descriptor": {"objective": objective}})
            return {"result": result}

        async def read_document(port, params):
            self.calls.append((f"{port.context}/read.document", params))
            result = []
            for item in params.get("items") or []:
                name = item.get("name")
                path = self.paths.get(name)
                if path:
                    result.append({"name": name, "ok": True, "target": {"kind": "local", "abs": path}})
                else:
                    result.append({"name": name, "ok": False, "error": {"code": "not_found"}})
            return {"result": result}

        async def meaning_query(_port, params):
            self.calls.append(("/root/meaning.query", params))
            relation_filter = next((item for item in params.get("filters") or [] if str(item.get("path", "")).endswith("_memory_id")), {})
            if relation_filter.get("path") == "objective.memory.revises_memory_id":
                return {"result": [{"ctx_id": self.CONTEXT, "name": "relating", "element_type": "document"}]}
            return {"result": []}

        self.engine.substitute(f"{self.CONTEXT}/read.meaning", read_meaning)
        self.engine.substitute(f"{self.CONTEXT}/read.document", read_document)
        self.engine.substitute("/root/meaning.query", meaning_query)

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            self.temporary.cleanup()

    @staticmethod
    def ref(name, context=CONTEXT):
        return {"ctx_id": context, "name": name, "element_kind": "document"}

    @covers(
        {"id": "morphing:fe12d8001537", "description": "Memory references and a requested depth become the corresponding stored contents."},
        {"id": "invariants:9c5aa5824c3d", "description": "Only memory Documents are read: a Document whose descriptor has no objective.memory branch is answered not_a_memory."},
        {"id": "invariants:216b818ccc8d", "description": "A memory whose objective.memory.state is not ready is never returned: answered not_ready."},
        {"id": "invariants:54cc019c74c4", "description": "The substance is the file named by brique.file, resolved through read.document from the architectural identity; never a path built from a string."},
        {"id": "invariants:6efed4313e18", "description": "The content returned is the stored value, unchanged: no summary, completion or reformulation is substituted for it."},
        {"id": "invariants:0a5715c1ee77", "description": "Only the requested depth is returned."},
        {"id": "invariants:aff307d3902b", "description": "No persistent write, no LLM inference."},
        {"id": "invariants:d0aeaa6c3c16", "description": "A failure concerning one memory is reported in its own entry; the others are still returned (batch contract)."},
        {"id": "invariants:98d48bd3bf78", "description": "Only what the caller may read is returned: the reflexive reads run with the rights of the caller's route, never wider."},
        {"id": "invariants:fb81905b6dd9", "description": "relations false (the default): the results are exactly as before."},
        {"id": "failure:0e4ecafae998", "description": "Fails with invalid when memories is absent or empty, an entry is not an element_ref of kind document, or depth is not evocation, description or full."},
    )
    async def test_batch_reads_exact_depth_and_keeps_per_memory_failures(self):
        before = self.engine.snapshot()
        result = await self.call({
            "memories": [self.ref("one"), self.ref("pending"), self.ref("ordinary"), self.ref("missing"), self.ref("two")],
            "depth": "description",
        })
        self.assertEqual(result["total"], 5)
        self.assertEqual(result["results"][0], {"memory": self.ref("one"), "depth": "description", "content": "one description", "ok": True})
        self.assertEqual([item["error"]["reason"] for item in result["results"][1:4]], ["not_ready", "not_a_memory", "not_found"])
        self.assertEqual(result["results"][4]["content"], "two description")
        self.assertEqual(self.engine.snapshot(), before)
        reflexive = [name for name, _ in self.calls if name.endswith(("/read.meaning", "/read.document"))]
        self.assertEqual(reflexive, [f"{self.CONTEXT}/read.meaning", f"{self.CONTEXT}/read.document"])
        self.assertFalse(any(name == "/root/llm/infer" for name, _ in self.calls))
        invalid = await self.response({"memories": [self.ref("one")], "depth": "summary"})
        self.assertEqual((invalid["status"], invalid["error"]["code"]), ("error", "invalid"))

    @covers({"id": "invariants:aceff735690c", "description": "relations true: the relations come from the descriptor of the memory read, related_by from one meaning.query on the three lists, restricted to ready memories the caller can read; nothing is written."})
    async def test_relations_are_declared_and_reverse_queried_only_when_requested(self):
        result = await self.call({"memories": [self.ref("one")], "depth": "full", "relations": True})
        item = result["results"][0]
        self.assertEqual(item["content"], self.substances["one"])
        self.assertEqual(item["relations"], [{"memory": self.ref("old", "/root/archive"), "kind": "complements"}])
        self.assertEqual(item["related_by"], [{"memory": self.ref("relating"), "kind": "revises", "evocation": "newer insight"}])
        self.assertFalse(item["related_truncated"])
        queries = [params for name, params in self.calls if name == "/root/meaning.query"]
        self.assertEqual(len(queries), 3)
