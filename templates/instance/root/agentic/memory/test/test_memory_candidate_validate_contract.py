from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class MemoryCandidateValidateContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/memory/memory.candidate.validate'

    def candidate(self, **overrides):
        candidate = {'associations': [{'ctx_id': '/root/example',
                           'element_kind': 'capacity',
                           'name': 'example.run'},
                          {'ctx_id': '/root/example',
                           'element_kind': 'matter',
                           'name': 'record'}],
         'context': '/root/example',
         'description': 'The proposed description',
         'evocation': 'An unverified statement',
         'experience': 'The alleged experience',
         'id': 'lesson',
         'relations': [{'kind': 'revises',
                        'memory': {'ctx_id': '/root/example',
                                   'element_kind': 'document',
                                   'name': 'earlier'}}],
         'semantic': {'topic': 'example'}}
        candidate.update(overrides)
        return candidate

    @covers(
        {"id": "morphing:8f42a8e0ebe9", "description": "A proposed experience becomes a structurally valid memory candidate or an explicit refusal."},
        {"id": "invariants:95ce346cb023", "description": "Structural validation is not a proof that the experience is true."},
    )
    async def test_structural_validation_preserves_the_claim_without_verifying_its_truth(self):
        candidate = self.candidate()
        before = self.engine.snapshot()
        result = await self.call({"candidate": dict(candidate, brique={"kind": "matter"})})
        self.assertEqual(result, {"candidate": candidate})
        self.assertEqual(self.engine.snapshot(), before)
        self.assertFalse(any(item.get("kind", "").startswith("matter_") for item in self.engine.observations))

    @covers(
        {"id": "failure:93cc23c9e9ad", "description": "invalid: the candidate does not conform to memory_candidate (missing or mistyped property, invalid id, association that is not an element_ref of kind capacity or matter, semantic that is not a nested object of short values)."},
        {"id": "failure:99b6f07ea262", "description": "invalid: a relation that is not a memory_relation (not an element_ref of kind document, unknown kind), names the memory itself, names a memory twice, or more than 16 relations."},
    )
    async def test_invalid_candidate(self):
        invalid = [None, self.candidate(id="Bad/Name"), self.candidate(context="/elsewhere"), self.candidate(evocation=""),
                   self.candidate(associations=[{"ctx_id": "/root", "element_kind": "invalid", "name": "x"}]),
                   self.candidate(semantic={"bad": "x" * 121})]
        relation = self.candidate()["relations"][0]
        invalid.extend((self.candidate(relations=[dict(relation, kind="invalid")]),
                        self.candidate(relations=[relation, relation]),
                        self.candidate(relations=[dict(relation, memory=dict(relation["memory"], name="lesson"))]),
                        self.candidate(relations=[dict(relation, memory=dict(relation["memory"], name=f"m{i}")) for i in range(17)])))
        for candidate in invalid:
            with self.subTest(candidate=str(candidate)[:100]):
                result = await self.response({"candidate": candidate})
                self.assertEqual((result["status"], result["error"]["code"]), ("error", "invalid"))
