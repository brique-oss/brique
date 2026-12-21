from __future__ import annotations

import json
import tempfile
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class MemoryPerceiveMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/memory/memory.perceive'

    @covers({"id": "failure:faffc1d06aad", "description": "invalid: empty situation, an element that is not an element_ref of kind capacity or matter, a semantic filter whose op is not EQ, LIKE or EXISTS or whose path is not under objective.memory.meaning, a limit out of bounds."}, capacity="/root/agentic/memory/memory.perceive")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class MemoryPerceiveContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/memory/memory.perceive"
    PUBLISH = {"ctx_id": "/root/shop", "element_kind": "capacity", "name": "order.publish"}

    async def configure_experiment(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="brique-memory-perceive-")
        directory = Path(self.temporary.name)
        publish_id = "ctx:/root/shop:capacity:order.publish"
        target_id = "ctx:/root/shop/orders:document:unit_mismatch"
        self.records = {
            ("/root/billing", "billing_side"): {
                "state": "ready", "associated": [publish_id], "meaning": {"execution": {"failure": "timeout"}},
                "evocation": "Billing also times out.",
            },
            ("/root/shop/orders", "unit_mismatch"): {
                "state": "ready", "associated": [publish_id], "meaning": {"execution": {"failure": "unit_mismatch"}},
                "evocation": "Publishing failed because units differed.",
            },
            ("/root/shop/orders", "local_only"): {
                "state": "ready", "associated": [], "meaning": {"execution": {"failure": "timeout"}},
                "evocation": "A local timeout happened.",
            },
            ("/root/shop/orders", "pending"): {
                "state": "pending", "associated": [], "meaning": {"execution": {"failure": "timeout"}},
                "evocation": "This must never be perceived.",
            },
        }
        for index in range(9):
            self.records[("/root/archive", f"revision_{index}")] = {
                "state": "ready", "associated": [], "meaning": {}, "revises": [target_id],
                "evocation": f"Revision {index}.",
            }
        self.paths = {}
        for (context, name), record in self.records.items():
            path = directory / f"{context.strip('/').replace('/', '_')}_{name}.json"
            path.write_text(json.dumps({
                "evocation": record["evocation"], "description": f"Description of {name}.", "experience": f"Experience of {name}."
            }), encoding="utf-8")
            self.paths[(context, name)] = str(path)
        self.calls = []

        async def meaning_query(_port, params):
            self.calls.append(("meaning.query", params))
            if params.get("ctx_id") == "/root/nowhere":
                raise FakeEngineError("unavailable", "context unavailable", {"reason": "context_unreachable"})
            filters = params.get("filters") or []
            relation = next((f for f in filters if str(f.get("path", "")).endswith("_memory_id")), None)
            association = next((f for f in filters if f.get("path") == "objective.memory.associated_element_id"), None)
            semantics = [f for f in filters if str(f.get("path", "")).startswith("objective.memory.meaning.")]
            rows = []
            for (context, name), record in sorted(self.records.items()):
                if record["state"] != "ready":
                    continue
                query_context = params.get("ctx_id") or "/root"
                if params.get("ctx_mode") == "strict" and context != query_context:
                    continue
                if params.get("ctx_mode") == "subtree" and query_context != "/root" and not (context == query_context or context.startswith(query_context + "/")):
                    continue
                if relation:
                    kind = relation["path"].split(".")[-1].removesuffix("_memory_id")
                    wanted = set(relation.get("value") or [])
                    if not wanted.intersection(record.get(kind) or []):
                        continue
                if association and not set(association.get("value") or []).intersection(record["associated"]):
                    continue
                if semantics:
                    expected = semantics[0].get("value")
                    if record["meaning"].get("execution", {}).get("failure") != expected:
                        continue
                rows.append({"ctx_id": context, "name": name, "element_type": "document"})
            return {"result": rows[: int(params.get("limit") or 400)]}

        async def read_meaning(port, params):
            self.calls.append((f"{port.context}/read.meaning", params))
            result = []
            for item in params.get("input") or []:
                name = item["element_name"]
                record = self.records.get((port.context, name))
                if record is None:
                    result.append({"element_name": name, "ok": False, "error": {"code": "not_found"}})
                    continue
                memory = {
                    "state": record["state"], "associated_element_id": record["associated"],
                    "meaning": record["meaning"],
                }
                for kind in ("revises", "contradicts", "complements"):
                    if record.get(kind):
                        memory[f"{kind}_memory_id"] = record[kind]
                result.append({"element_name": name, "ok": True, "descriptor": {"objective": {"memory": memory}}})
            return {"result": result}

        async def read_document(port, params):
            self.calls.append((f"{port.context}/read.document", params))
            result = []
            for item in params.get("items") or []:
                name = item["name"]
                path = self.paths.get((port.context, name))
                result.append({"name": name, "ok": bool(path), **({"target": {"kind": "local", "abs": path}} if path else {"error": {"code": "not_found"}})})
            return {"result": result}

        self.engine.substitute("/root/meaning.query", meaning_query)
        for context in {context for context, _ in self.records}:
            self.engine.substitute(f"{context}/read.meaning", read_meaning)
            self.engine.substitute(f"{context}/read.document", read_document)

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            self.temporary.cleanup()

    @staticmethod
    def names(result):
        return [(item["memory"]["ctx_id"], item["memory"]["name"]) for item in result["memories"]]

    @covers(
        {"id": "morphing:161c75398c85", "description": "A situated encounter becomes a bounded view of its accessible memories."},
        {"id": "invariants:39e403625ea0", "description": "Situated and associative matches are united; semantic filters then restrict the union; with neither Contexts nor elements, the semantic filters search the whole instance. Semantic filters are meaning.query filters (EXISTS without value tests the path, EXISTS with keys under the path tests those keys); a semantic search that meaning.query refuses is reported in unavailable (kind semantic) and finds nothing."},
        {"id": "invariants:750dd49b50bd", "description": "Associations cross Context boundaries."},
        {"id": "invariants:b50f58417c3b", "description": "Only ready memories are returned (objective.memory.state = ready in every search)."},
        {"id": "invariants:f12609f78666", "description": "Memories are deduplicated by architectural identity; matched_by keeps every reason."},
        {"id": "invariants:74630642057c", "description": "Order is deterministic: memories associated with an encountered element first, then those only located in a Context, then those only found by meaning; inside each group by Context then name."},
        {"id": "invariants:172e6082bdc2", "description": "The canonical identities of the elements are built by the same function as in memory.memorize."},
        {"id": "invariants:69cfc55eb7db", "description": "Every evocation carries related_by (agentic_memory section 91, section 93): the ready memories that revise, contradict or complement it, each with its kind and evocation, at most 8 (related_truncated beyond), ordered by kind (revises, contradicts, complements) then Context then name."},
        {"id": "invariants:567b7dd026a2", "description": "A memory related to by others is still returned; the relating memories are named in its related_by, never added to the memories returned, and never subject to the limit."},
    )
    async def test_situated_associative_and_semantic_matches_are_stable_and_related(self):
        result = await self.call({"contexts": ["/root/shop/orders"], "elements": [self.PUBLISH]})
        self.assertEqual(self.names(result), [
            ("/root/billing", "billing_side"), ("/root/shop/orders", "unit_mismatch"), ("/root/shop/orders", "local_only")
        ])
        by_name = {item["memory"]["name"]: item for item in result["memories"]}
        self.assertEqual(by_name["unit_mismatch"]["matched_by"], {"context": True, "elements": [self.PUBLISH], "semantic": False})
        self.assertEqual(by_name["billing_side"]["matched_by"], {"context": False, "elements": [self.PUBLISH], "semantic": False})
        self.assertNotIn("pending", by_name)
        related = by_name["unit_mismatch"]
        self.assertEqual(len(related["related_by"]), 8)
        self.assertTrue(related["related_truncated"])
        self.assertEqual([item["memory"]["name"] for item in related["related_by"]], [f"revision_{i}" for i in range(8)])
        self.assertFalse(any(name.startswith("revision_") for _, name in self.names(result)))
        timeout = [{"path": "objective.memory.meaning.execution.failure", "op": "eq", "value": "timeout"}]
        restricted = await self.call({"contexts": ["/root/shop/orders"], "elements": [self.PUBLISH], "semantic_filters": timeout})
        self.assertEqual(self.names(restricted), [("/root/billing", "billing_side"), ("/root/shop/orders", "local_only")])
        semantic_only = await self.call({"semantic_filters": timeout})
        self.assertEqual(self.names(semantic_only), [("/root/billing", "billing_side"), ("/root/shop/orders", "local_only")])

    @covers(
        {"id": "invariants:6d341a16cad4", "description": "Exclusions are applied before the limit and the size bound."},
        {"id": "invariants:0e4805557cf3", "description": "Truncation is reported, never presented as exhaustive."},
        {"id": "invariants:3f14532d4270", "description": "The internal search examines at most a bounded number of candidates (setting) to fill the report; it never traverses the whole memory."},
        {"id": "invariants:c2566e048804", "description": "Only evocations are returned; no persistent write, no LLM inference."},
    )
    async def test_exclusion_bounds_and_side_effect_freedom_are_explicit(self):
        before = self.engine.snapshot()
        excluded = {"ctx_id": "/root/billing", "element_kind": "document", "name": "billing_side"}
        result = await self.call({"contexts": ["/root/shop/orders"], "elements": [self.PUBLISH], "exclude_memories": [excluded], "limit": 2})
        self.assertEqual(self.names(result), [("/root/shop/orders", "unit_mismatch"), ("/root/shop/orders", "local_only")])
        self.assertFalse(result["truncated"])
        cut = await self.call({"contexts": ["/root/shop/orders"], "elements": [self.PUBLISH], "limit": 2})
        self.assertEqual((len(cut["memories"]), cut["truncated"]), (2, True))
        small = await self.call({"contexts": ["/root/shop/orders"], "elements": [self.PUBLISH], "max_report_bytes": 1})
        self.assertEqual((len(small["memories"]), small["truncated"]), (1, True))
        self.assertTrue(all(set(item) == {"memory", "evocation", "matched_by", "related_by", "related_truncated"} for item in result["memories"]))
        self.assertEqual(self.engine.snapshot(), before)
        queries = [params for name, params in self.calls if name == "meaning.query"]
        self.assertTrue(queries)
        self.assertTrue(all(params["limit"] == 400 for params in queries))
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/llm/infer", called)
        self.assertFalse(any(ref.endswith(("/edit.create", "/edit.patch_meaning", "/meaning.update")) for ref in called))

    @covers(
        {"id": "invariants:c47846ac27c9", "description": "A situation with no Context, no element and no semantic filter is invalid: it never triggers an exhaustive search of the memory."},
        {"id": "failure:faffc1d06aad", "description": "invalid: empty situation, an element that is not an element_ref of kind capacity or matter, a semantic filter whose op is not EQ, LIKE or EXISTS or whose path is not under objective.memory.meaning, a limit out of bounds."},
    )
    async def test_invalid_situations_never_search_and_unavailable_searches_do_not_hide_others(self):
        invalid_cases = ({}, {"contexts": ["root/shop"]}, {"elements": [{"ctx_id": "/root", "element_kind": "document", "name": "x"}]},
                         {"semantic_filters": [{"path": "objective.name", "op": "EQ", "value": "x"}]}, {"contexts": ["/root"], "limit": 0})
        for params in invalid_cases:
            with self.subTest(params=params):
                answer = await self.response(params)
                self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "invalid"))
        self.assertFalse([params for name, params in self.calls if name == "meaning.query"])
        partial = await self.call({"contexts": ["/root/nowhere", "/root/shop/orders"]})
        self.assertEqual(self.names(partial), [("/root/shop/orders", "local_only"), ("/root/shop/orders", "unit_mismatch")])
        self.assertEqual(partial["unavailable"], [{"kind": "context", "ref": "/root/nowhere", "reason": "context_unreachable"}])
