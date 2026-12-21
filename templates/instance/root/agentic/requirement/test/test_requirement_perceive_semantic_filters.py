"""requirement.perceive and its semantic filters: what it refuses itself (an op outside EQ, LIKE, EXISTS), what it
forwards to meaning.query unchanged (EXISTS with keys under the path), and how a semantic search that meaning.query
refuses is reported (unavailable, kind semantic). Reuses the fixture of test_requirement_perceive_contract without
running its tests again."""
from __future__ import annotations

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError

import test_requirement_perceive_contract as base

MEANING = "objective.requirement.meaning"
DOMAIN = "objective.requirement.meaning.domain"
SCOPE = "objective.requirement.meaning.scope"


class RequirementPerceiveSemanticFiltersContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = base.INSTANCE_ROOT
    CAPACITY_REF = base.RequirementPerceiveContract.CAPACITY_REF
    configure_experiment = base.RequirementPerceiveContract.configure_experiment
    names = staticmethod(base.RequirementPerceiveContract.names)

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

    def semantic_queries(self):
        return [params["filters"] for name, params in self.calls
                if name == "meaning.query" and any(str(f.get("path", "")).startswith(MEANING + ".") for f in params["filters"])]

    @covers({"id": "failure:10f91af56953", "description": "invalid: empty situation without scope world, an unknown scope or context_mode, an element that is not an element_ref of an admitted kind, a semantic filter whose op is not EQ, LIKE or EXISTS or whose path is not strictly under objective.requirement.meaning, a status outside open, satisfied, obsolete, a limit out of bounds."})
    async def test_an_op_outside_eq_like_exists_is_invalid_and_never_searches(self):
        for op in ("GT", "HAS_KEY", ""):
            with self.subTest(op=op):
                answer = await self.response({"semantic_filters": [{"path": DOMAIN, "op": op, "value": "planning"}]})
                self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "invalid"))
        self.assertFalse([params for name, params in self.calls if name == "meaning.query"])

    @covers({"id": "invariants:39e403625ea0", "description": "Situated and associative matches are united; semantic filters then restrict the union; with neither Contexts nor elements, the semantic filters search the whole instance. Semantic filters are meaning.query filters (EXISTS without value tests the path, EXISTS with keys under the path tests those keys); a semantic search that meaning.query refuses is reported in unavailable (kind semantic) and finds nothing."})
    async def test_exists_filters_reach_meaning_query_unchanged(self):
        filters = [
            {"path": SCOPE, "op": "exists", "value": ["area", "priority"], "match": "ANY"},
            {"path": DOMAIN, "op": "EXISTS"},
        ]
        await self.call({"semantic_filters": filters})
        semantic = self.semantic_queries()
        self.assertEqual(len(semantic), 1)
        self.assertEqual([f for f in semantic[0] if str(f.get("path", "")).startswith(MEANING)], [
            {"path": SCOPE, "op": "EXISTS", "value": ["area", "priority"], "match": "ANY"},
            {"path": DOMAIN, "op": "EXISTS"},
        ])

    @covers({"id": "invariants:39e403625ea0", "description": "Situated and associative matches are united; semantic filters then restrict the union; with neither Contexts nor elements, the semantic filters search the whole instance. Semantic filters are meaning.query filters (EXISTS without value tests the path, EXISTS with keys under the path tests those keys); a semantic search that meaning.query refuses is reported in unavailable (kind semantic) and finds nothing."})
    async def test_a_semantic_search_meaning_query_refuses_is_unavailable_and_finds_nothing(self):
        self.refuse_invalid_exists_keys()
        filters = [{"path": MEANING + ".domain", "op": "EXISTS", "value": "scope.kind"}]
        for situation in ({}, {"contexts": ["/root/shop"]}):
            with self.subTest(situation=situation):
                answer = await self.call({**situation, "semantic_filters": filters})
                self.assertEqual(self.names(answer), [])
                self.assertIn({"kind": "semantic", "ref": filters, "reason": "invalid_filter"}, answer["unavailable"])
