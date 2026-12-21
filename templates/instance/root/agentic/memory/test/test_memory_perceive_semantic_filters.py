"""memory.perceive and its semantic filters: what it refuses itself (an op outside EQ, LIKE, EXISTS), what it
forwards to meaning.query unchanged (EXISTS with keys under the path), and how a semantic search that meaning.query
refuses is reported (unavailable, kind semantic). Reuses the fixture of test_memory_perceive_contract without
running its tests again."""
from __future__ import annotations

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError

import test_memory_perceive_contract as base

FAILURE = "objective.memory.meaning.execution.failure"
EXECUTION = "objective.memory.meaning.execution"


class MemoryPerceiveSemanticFiltersContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = base.INSTANCE_ROOT
    CAPACITY_REF = base.MemoryPerceiveContract.CAPACITY_REF
    configure_experiment = base.MemoryPerceiveContract.configure_experiment
    names = staticmethod(base.MemoryPerceiveContract.names)

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            self.temporary.cleanup()

    def refuse_invalid_exists_keys(self):
        """meaning.query as the engine answers it: a dotted EXISTS key is refused."""
        answer = self.engine.capacities["/root/meaning.query"]

        async def meaning_query(port, params):
            for f in params.get("filters") or []:
                keys = f.get("value")
                keys = [keys] if isinstance(keys, str) else keys or []
                if f.get("op") == "EXISTS" and any("." in key for key in keys):
                    self.calls.append(("meaning.query", params))
                    raise FakeEngineError("invalid", "EXISTS values are keys: one path segment, without a dot", {"reason": "invalid_filter"})
            return await answer(port, params)

        self.engine.substitute("/root/meaning.query", meaning_query)

    @covers({"id": "failure:faffc1d06aad", "description": "invalid: empty situation, an element that is not an element_ref of kind capacity or matter, a semantic filter whose op is not EQ, LIKE or EXISTS or whose path is not under objective.memory.meaning, a limit out of bounds."})
    async def test_an_op_outside_eq_like_exists_is_invalid_and_never_searches(self):
        for op in ("GT", "HAS_KEY", ""):
            with self.subTest(op=op):
                answer = await self.response({"semantic_filters": [{"path": FAILURE, "op": op, "value": "timeout"}]})
                self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "invalid"))
        self.assertFalse([params for name, params in self.calls if name == "meaning.query"])

    @covers({"id": "invariants:39e403625ea0", "description": "Situated and associative matches are united; semantic filters then restrict the union; with neither Contexts nor elements, the semantic filters search the whole instance. Semantic filters are meaning.query filters (EXISTS without value tests the path, EXISTS with keys under the path tests those keys); a semantic search that meaning.query refuses is reported in unavailable (kind semantic) and finds nothing."})
    async def test_exists_filters_reach_meaning_query_unchanged(self):
        filters = [
            {"path": EXECUTION, "op": "exists", "value": ["failure", "retry"], "match": "ANY"},
            {"path": FAILURE, "op": "EXISTS"},
        ]
        await self.call({"semantic_filters": filters})
        semantic = [params["filters"] for name, params in self.calls
                    if name == "meaning.query" and any(f.get("path", "").startswith("objective.memory.meaning.") for f in params["filters"])]
        self.assertEqual(len(semantic), 1)
        self.assertEqual(semantic[0][:2], [
            {"path": EXECUTION, "op": "EXISTS", "value": ["failure", "retry"], "match": "ANY"},
            {"path": FAILURE, "op": "EXISTS"},
        ])

    @covers({"id": "invariants:39e403625ea0", "description": "Situated and associative matches are united; semantic filters then restrict the union; with neither Contexts nor elements, the semantic filters search the whole instance. Semantic filters are meaning.query filters (EXISTS without value tests the path, EXISTS with keys under the path tests those keys); a semantic search that meaning.query refuses is reported in unavailable (kind semantic) and finds nothing."})
    async def test_a_semantic_search_meaning_query_refuses_is_unavailable_and_finds_nothing(self):
        self.refuse_invalid_exists_keys()
        filters = [{"path": EXECUTION, "op": "EXISTS", "value": "failure.kind"}]
        for situation in ({}, {"contexts": ["/root/shop/orders"]}):
            with self.subTest(situation=situation):
                answer = await self.call({**situation, "semantic_filters": filters})
                self.assertEqual(self.names(answer), [])
                self.assertIn({"kind": "semantic", "ref": filters, "reason": "invalid_filter"}, answer["unavailable"])
