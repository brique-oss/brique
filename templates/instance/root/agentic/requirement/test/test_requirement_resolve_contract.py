from __future__ import annotations

import json
import tempfile
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class RequirementResolveMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/requirement/requirement.resolve'

    @covers({"id": "failure:cdbbc0944e66", "description": "invalid: requirement not an element_ref of kind document, status not satisfied or obsolete, resolution.description empty or not a string, an element that is not an element_ref of an admitted kind."}, capacity="/root/agentic/requirement/requirement.resolve")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class RequirementResolveContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/requirement/requirement.resolve"
    CONTEXT = "/root/agentic"
    SOLVER = {"ctx_id": "/root/shop", "element_kind": "capacity", "name": "constraint.solve"}

    async def configure_experiment(self):
        base = {"state": "ready", "status": "open", "candidate_hash": "candidate", "meaning": {"domain": "planning"},
                "associated_element_id": ["ctx:/root/agentic/runtime:capacity:pilot.activate"]}
        self.branches = {"need": dict(base), "pending": {**base, "state": "pending"}, "plain": None}
        self.calls = []
        self.refuse_patch = False
        self.race_resolution = None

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

        async def patch(port, params):
            self.calls.append((f"{port.context}/edit.patch_meaning", params))
            if self.refuse_patch:
                raise FakeEngineError("refused", "not authorized", {"reason": "capability_denied"})
            item = (params.get("items") or [{}])[0]
            branch = self.branches[item["name"]]
            if self.race_resolution is not None:
                status, resolution = self.race_resolution
                self.race_resolution = None
                branch.update(status=status, resolution=resolution)
                return {"result": [{"ok": False, "name": item["name"], "error": {"code": "invalid", "message": "test failed", "details": {"reason": "invalid_payload"}}}]}
            if branch["state"] != "ready" or branch["status"] != "open":
                return {"result": [{"ok": False, "name": item["name"], "error": {"code": "invalid", "message": "test failed"}}]}
            operations = item["semantic_patch"]["operations"]
            self.assertEqual([(op["op"], op["path"][-1]) for op in operations],
                             [("test", "state"), ("test", "status"), ("set", "status"), ("set", "resolution")])
            branch.update(status=operations[2]["value"], resolution=operations[3]["value"])
            return {"result": [{"ok": True, "name": item["name"], "type": "document"}]}

        async def query(_port, params):
            self.calls.append(("/root/meaning.query", params))
            wanted_name = next((f["value"] for f in params.get("filters") or [] if f.get("path") == "objective.name"), "")
            wanted_status = next((f["value"] for f in params.get("filters") or [] if f.get("path") == "objective.requirement.status"), "")
            branch = self.branches.get(wanted_name)
            return {"result": ([{"ctx_id": self.CONTEXT, "name": wanted_name, "element_type": "document"}]
                               if isinstance(branch, dict) and branch.get("status") == wanted_status else [])}

        async def unreachable(_port, _params):
            raise FakeEngineError("unavailable", "context unreachable", {"reason": "context_unreachable"})

        self.engine.substitute(f"{self.CONTEXT}/read.meaning", read_meaning)
        self.engine.substitute(f"{self.CONTEXT}/edit.patch_meaning", patch)
        self.engine.substitute("/root/nowhere/read.meaning", unreachable)
        self.engine.substitute("/root/meaning.query", query)

    @classmethod
    def ref(cls, name="need", context=None):
        return {"ctx_id": context or cls.CONTEXT, "element_kind": "document", "name": name}

    @classmethod
    def params(cls, status="satisfied", description="constraint.solve resolves it", elements=None, name="need"):
        return {"requirement": cls.ref(name), "status": status,
                "resolution": {"description": description, "elements": [cls.SOLVER] if elements is None else elements}}

    @covers(
        {"id": "morphing:24ba43cbe31f", "description": "An open Requirement and the assessment of an architect become a closed Requirement carrying its resolution."},
        {"id": "invariants:ccf599f35e82", "description": "The resolution elements are checked as element_ref, not for their existence (as the associations of requirement.emit): an element just built may not be projected yet, and one may be renamed or removed later."},
        {"id": "invariants:1dd97dac020e", "description": "The status and the resolution are written together, in one edit.patch_meaning item applied atomically by the engine; its operations first test objective.requirement.state = ready and objective.requirement.status = open, so that two resolutions of the same Requirement, in the same or in different wrapper processes, cannot both succeed (compare-and-set on the descriptor, test_failed for the loser)."},
        {"id": "invariants:9d421a9908f9", "description": "candidate_hash, meaning, associated_element_id, state and the substance are never changed: the need stays as it was expressed."},
        {"id": "invariants:d076780d58a5", "description": "The resolution is written under objective.requirement.resolution, never under meaning nor objective.cognition; its elements are stored as engine identities in resolved_element_id and its text in description, two names the vocabulary excludes."},
        {"id": "invariants:86a1feb3825f", "description": "The resolution records the assessment of the authorised architect; it is not an objective proof of satisfaction."},
        {"id": "invariants:cf2baab8c73c", "description": "No LLM inference, no other write."},
        {"id": "success:c8e49ca2dbb4", "description": "The descriptor carries the terminal status and the resolution, and meaning.query finds the Requirement with that status (indexed true), or the projection is not yet established within the bound (indexed false, the descriptor is nevertheless written)."},
    )
    async def test_open_requirement_is_closed_by_one_conditional_patch(self):
        before = dict(self.branches["need"])
        result = await self.call(self.params(elements=[self.SOLVER, self.SOLVER]))
        self.assertEqual(result, {"requirement": self.ref(), "status": "satisfied", "resolved": True, "indexed": True})
        branch = self.branches["need"]
        self.assertEqual(branch["resolution"], {"description": "constraint.solve resolves it", "resolved_element_id": ["ctx:/root/shop:capacity:constraint.solve"]})
        self.assertEqual({key: branch[key] for key in before if key != "status"}, {key: value for key, value in before.items() if key != "status"})
        self.assertNotIn("cognition", branch)
        self.assertEqual([name for name, _ in self.calls], [f"{self.CONTEXT}/read.meaning", f"{self.CONTEXT}/edit.patch_meaning", "/root/meaning.query"])
        called = [item["capacity_ref"] for item in self.engine.observations if item.get("kind") == "capacity_call"]
        self.assertNotIn("/root/llm/infer", called)

    @covers(
        {"id": "invariants:acd71db354d1", "description": "Only open -> satisfied and open -> obsolete are permitted; a terminal Requirement is never reopened nor moved to the other terminal status."},
        {"id": "invariants:36ac587df120", "description": "The same resolution again (same status, same description, same resolved_element_id) is confirmed with resolved false; a different one on a terminal Requirement is a conflict."},
        {"id": "failure:84867692604a", "description": "conflict: the Requirement is already terminal with another status or another resolution, or another resolution closed it between the read and the patch (test_failed)."},
    )
    async def test_terminal_idempotence_and_competing_resolution_conflict(self):
        first = await self.call(self.params())
        self.assertTrue(first["resolved"])
        self.calls.clear()
        same = await self.call(self.params())
        self.assertFalse(same["resolved"])
        self.assertNotIn(f"{self.CONTEXT}/edit.patch_meaning", [name for name, _ in self.calls])
        moved = await self.response(self.params(status="obsolete", description="obsolete", elements=[]))
        self.assertEqual((moved["status"], moved["error"]["code"]), ("error", "conflict"))

        self.branches["need"].update(status="open")
        self.branches["need"].pop("resolution", None)
        other = {"description": "another", "resolved_element_id": []}
        self.race_resolution = ("satisfied", other)
        raced = await self.response(self.params())
        self.assertEqual((raced["status"], raced["error"]["code"]), ("error", "conflict"))

    @covers(
        {"id": "invariants:d5fda3952818", "description": "The engine rights of the caller's route apply to the edit: editing the Document must be allowed to the caller; requirement.resolve acquires no wider right."},
        {"id": "failure:cdbbc0944e66", "description": "invalid: requirement not an element_ref of kind document, status not satisfied or obsolete, resolution.description empty or not a string, an element that is not an element_ref of an admitted kind."},
        {"id": "failure:e102e90938b7", "description": "not_found: the Requirement Document does not exist, or its Context is not a Context of the instance."},
        {"id": "failure:74d09ead99c7", "description": "not_a_requirement: the Document has no objective.requirement branch."},
        {"id": "failure:d7ddef7af559", "description": "not_ready: the Requirement is pending."},
        {"id": "failure:ecf20a53c1b6", "description": "refused: the caller may not edit the Document."},
    )
    async def test_validation_state_existence_and_rights_failures_are_typed(self):
        invalid = await self.response(self.params(status="open"))
        self.assertEqual((invalid["status"], invalid["error"]["code"]), ("error", "invalid"))
        for name, code, reason in (("missing", "not_found", None), ("plain", "invalid", "not_a_requirement"), ("pending", "refused", "not_ready")):
            answer = await self.response(self.params(name=name))
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", code))
            if reason:
                self.assertEqual(answer["error"]["details"]["reason"], reason)
        unknown = await self.response({**self.params(), "requirement": self.ref("x", "/root/nowhere")})
        self.assertEqual((unknown["status"], unknown["error"]["code"]), ("error", "not_found"))
        self.refuse_patch = True
        refused = await self.response(self.params())
        self.assertEqual((refused["status"], refused["error"]["code"], refused["error"]["details"]["reason"]), ("error", "refused", "capability_denied"))
