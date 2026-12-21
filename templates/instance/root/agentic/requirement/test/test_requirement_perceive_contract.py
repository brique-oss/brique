from __future__ import annotations

import json
import tempfile
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class RequirementPerceiveMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/requirement/requirement.perceive'

    @covers({"id": "failure:10f91af56953", "description": "invalid: empty situation without scope world, an unknown scope or context_mode, an element that is not an element_ref of an admitted kind, a semantic filter whose op is not EQ, LIKE or EXISTS or whose path is not strictly under objective.requirement.meaning, a status outside open, satisfied, obsolete, a limit out of bounds."}, capacity="/root/agentic/requirement/requirement.perceive")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class RequirementPerceiveContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/requirement/requirement.perceive"
    ELEMENT = {"ctx_id": "/root/shop", "element_kind": "capacity", "name": "constraint.solve"}

    async def configure_experiment(self):
        self.temporary = tempfile.TemporaryDirectory(prefix="brique-requirement-perceive-")
        directory = Path(self.temporary.name)
        element_id = "ctx:/root/shop:capacity:constraint.solve"
        self.records = {
            ("/root/billing", "billing_need"): {"state": "ready", "status": "open", "associated": [element_id], "meaning": {"domain": "planning"}, "evocation": "Billing needs constraints."},
            ("/root/shop", "associated_need"): {"state": "ready", "status": "open", "associated": [element_id], "meaning": {"domain": "planning"}, "evocation": "Shop needs a solver."},
            ("/root/shop", "local_need"): {"state": "ready", "status": "open", "associated": [], "meaning": {"domain": "delivery"}, "evocation": "Shop needs delivery."},
            ("/root/shop", "stale_closed"): {"state": "ready", "status": "satisfied", "associated": [], "meaning": {"domain": "planning"}, "evocation": "Already solved."},
            ("/root/shop", "pending"): {"state": "pending", "status": "open", "associated": [], "meaning": {"domain": "planning"}, "evocation": "Not published."},
        }
        self.paths = {}
        for (context, name), record in self.records.items():
            path = directory / f"{context.strip('/').replace('/', '_')}_{name}.requirement"
            path.write_text(json.dumps({"evocation": record["evocation"], "description": name, "requirement": {
                "situation": "s", "need": "n", "purpose": "p", "constraints": [], "expected_results": ["r"],
            }}), encoding="utf-8")
            self.paths[(context, name)] = str(path)
        self.calls = []

        async def query(_port, params):
            self.calls.append(("meaning.query", params))
            if params.get("ctx_id") == "/root/nowhere":
                raise FakeEngineError("unavailable", "unreachable", {"reason": "context_unreachable"})
            filters = params.get("filters") or []
            association = next((f for f in filters if f.get("path") == "objective.requirement.associated_element_id"), None)
            semantic = next((f for f in filters if str(f.get("path", "")).startswith("objective.requirement.meaning.")), None)
            wanted_status = next((set(f.get("value") or []) for f in filters if f.get("path") == "objective.requirement.status"), {"open"})
            rows = []
            for (context, name), record in sorted(self.records.items()):
                qctx = params.get("ctx_id") or "/root"
                mode = params.get("ctx_mode") or "strict"
                if mode == "strict" and context != qctx:
                    continue
                if mode == "subtree" and qctx != "/root" and not (context == qctx or context.startswith(qctx + "/")):
                    continue
                if record["state"] != "ready":
                    continue
                # stale_closed deliberately simulates a stale index row for open.
                if record["status"] not in wanted_status and name != "stale_closed":
                    continue
                if association and not set(association.get("value") or []).intersection(record["associated"]):
                    continue
                if semantic and record["meaning"].get("domain") != semantic.get("value"):
                    continue
                rows.append({"ctx_id": context, "name": name, "element_type": "document"})
            return {"result": rows[: int(params.get("limit") or 400)]}

        async def objectives(port, params):
            self.calls.append((f"{port.context}/read.meaning", params))
            result = []
            for item in params.get("input") or []:
                record = self.records.get((port.context, item["element_name"]))
                if record is None:
                    result.append({"element_name": item["element_name"], "ok": False, "error": {"code": "not_found"}})
                else:
                    result.append({"element_name": item["element_name"], "ok": True, "descriptor": {"objective": {"requirement": {
                        "state": record["state"], "status": record["status"], "associated_element_id": record["associated"], "meaning": record["meaning"],
                    }}}})
            return {"result": result}

        async def documents(port, params):
            self.calls.append((f"{port.context}/read.document", params))
            return {"result": [{"name": item["name"], "ok": True, "target": {"kind": "local", "abs": self.paths[(port.context, item["name"])]}}
                               for item in params.get("items") or []]}

        self.engine.substitute("/root/meaning.query", query)
        for context in {ctx for ctx, _ in self.records}:
            self.engine.substitute(f"{context}/read.meaning", objectives)
            self.engine.substitute(f"{context}/read.document", documents)

    async def asyncTearDown(self):
        try:
            await super().asyncTearDown()
        finally:
            self.temporary.cleanup()

    @staticmethod
    def names(result):
        return [(item["requirement"]["ctx_id"], item["requirement"]["name"]) for item in result["requirements"]]

    @covers(
        {"id": "morphing:b64803348a82", "description": "A situated encounter, or the explicit browsing of the world, becomes a bounded view of the accessible Requirements of the requested status."},
        {"id": "invariants:39e403625ea0", "description": "Situated and associative matches are united; semantic filters then restrict the union; with neither Contexts nor elements, the semantic filters search the whole instance. Semantic filters are meaning.query filters (EXISTS without value tests the path, EXISTS with keys under the path tests those keys); a semantic search that meaning.query refuses is reported in unavailable (kind semantic) and finds nothing."},
        {"id": "invariants:750dd49b50bd", "description": "Associations cross Context boundaries."},
        {"id": "invariants:0a22cbfc5a57", "description": "Only ready Requirements of a requested status are returned (objective.requirement.state = ready and objective.requirement.status in status, in every search), and both are checked again against the current descriptor before being reported: a stale index never yields one."},
        {"id": "invariants:dba77bd0d017", "description": "Requirements are deduplicated by architectural identity; matched_by keeps every reason."},
        {"id": "invariants:270c034ff66b", "description": "Order is deterministic: Requirements associated with an encountered element first, then those located in a Context, then the others; inside each group by Context then name."},
        {"id": "invariants:c2566e048804", "description": "Only evocations are returned; no persistent write, no LLM inference."},
        {"id": "invariants:9836d30905b6", "description": "The canonical identities of the elements are built by the same function as in requirement.emit."},
    )
    async def test_situated_associative_semantic_matches_are_current_and_deterministic(self):
        before = self.engine.snapshot()
        result = await self.call({"contexts": ["/root/shop"], "elements": [self.ELEMENT], "status": ["open"]})
        self.assertEqual(self.names(result), [("/root/billing", "billing_need"), ("/root/shop", "associated_need"), ("/root/shop", "local_need")])
        by_name = {item["requirement"]["name"]: item for item in result["requirements"]}
        self.assertEqual(by_name["associated_need"]["matched_by"], {"context": True, "elements": [self.ELEMENT], "semantic": False})
        self.assertNotIn("stale_closed", by_name)
        filters = [{"path": "objective.requirement.meaning.domain", "op": "eq", "value": "planning"}]
        restricted = await self.call({"contexts": ["/root/shop"], "elements": [self.ELEMENT], "semantic_filters": filters, "status": ["open"]})
        self.assertEqual(self.names(restricted), [("/root/billing", "billing_need"), ("/root/shop", "associated_need")])
        self.assertEqual(self.engine.snapshot(), before)
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/llm/infer", called)

    @covers(
        {"id": "invariants:162a9221cb7e", "description": "With scope world, every search is the one meaning.query over /root (ctx_mode subtree) with the ready and status filters, narrowed by the situation when one is given."},
        {"id": "invariants:6d341a16cad4", "description": "Exclusions are applied before the limit and the size bound."},
        {"id": "invariants:6ad2ae3090ab", "description": "Truncation is reported, never presented as exhaustive; a first evocation larger than the size bound is not returned, it is reported truncated."},
        {"id": "invariants:98093b3dc7a8", "description": "The internal search examines at most a bounded number of candidates (setting, as for memory.perceive); a search cut by that bound or by the pagination of meaning.query reports truncated."},
        {"id": "invariants:eca5b1e0c26c", "description": "An inaccessible search or read is reported in unavailable, never silently dropped."},
    )
    async def test_world_browse_exclusion_size_and_unavailable_are_explicit(self):
        world = await self.call({"scope": "world", "status": ["open"], "limit": 2})
        self.assertEqual((len(world["requirements"]), world["truncated"]), (2, True))
        world_queries = [params for name, params in self.calls if name == "meaning.query"]
        self.assertEqual(len(world_queries), 1)
        self.assertEqual((world_queries[0]["ctx_id"], world_queries[0]["ctx_mode"], world_queries[0]["limit"]), ("/root", "subtree", 400))
        excluded = {"ctx_id": "/root/billing", "element_kind": "document", "name": "billing_need"}
        narrowed = await self.call({"contexts": ["/root/shop"], "elements": [self.ELEMENT], "exclude_requirements": [excluded], "limit": 3})
        self.assertEqual(self.names(narrowed), [("/root/shop", "associated_need"), ("/root/shop", "local_need")])
        self.assertFalse(narrowed["truncated"])
        tiny = await self.call({"contexts": ["/root/shop"], "max_report_bytes": 1})
        self.assertEqual((tiny["requirements"], tiny["truncated"]), ([], True))
        partial = await self.call({"contexts": ["/root/nowhere", "/root/shop"]})
        self.assertIn({"kind": "context", "ref": "/root/nowhere", "reason": "context_unreachable"}, partial["unavailable"])

    @covers(
        {"id": "invariants:753a61ec0a46", "description": "A situation with no Context, no element and no semantic filter is invalid unless scope is world: an exhaustive search is never implicit."},
        {"id": "failure:10f91af56953", "description": "invalid: empty situation without scope world, an unknown scope or context_mode, an element that is not an element_ref of an admitted kind, a semantic filter whose op is not EQ, LIKE or EXISTS or whose path is not strictly under objective.requirement.meaning, a status outside open, satisfied, obsolete, a limit out of bounds."},
    )
    async def test_invalid_situations_never_search(self):
        cases = ({}, {"scope": "instance"}, {"contexts": ["root/shop"]}, {"contexts": ["/root"], "context_mode": "all"},
                 {"contexts": ["/root"], "status": ["closed"]}, {"semantic_filters": [{"path": "objective.requirement.meaning", "op": "EQ", "value": "x"}]},
                 {"contexts": ["/root"], "limit": 0})
        for params in cases:
            with self.subTest(params=params):
                answer = await self.response(params)
                self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "invalid"))
        self.assertFalse([params for name, params in self.calls if name == "meaning.query"])
