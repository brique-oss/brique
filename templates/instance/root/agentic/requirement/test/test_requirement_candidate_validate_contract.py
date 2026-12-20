from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class RequirementCandidateValidateContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/requirement/requirement.candidate.validate'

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
         'id': 'lesson',
         'requirement': {'constraints': [],
                         'expected_results': ['A result'],
                         'need': 'A solver',
                         'purpose': 'Planning',
                         'situation': 'A need'},
         'semantic': {'topic': 'example'}}
        candidate.update(overrides)
        return candidate

    @covers(
        {"id": "morphing:82155dd6b045", "description": "A proposed need becomes a structurally valid requirement candidate or an explicit refusal."},
        {"id": "invariants:7faf480ca0af", "description": "Structural validation is not a proof that the need is real or relevant."},
    )
    async def test_structural_validation_preserves_the_claim_without_verifying_its_truth(self):
        candidate = self.candidate()
        before = self.engine.snapshot()
        result = await self.call({"candidate": dict(candidate, brique={"kind": "matter"})})
        self.assertEqual(result, {"candidate": candidate})
        self.assertEqual(self.engine.snapshot(), before)
        self.assertFalse(any(item.get("kind", "").startswith("matter_") for item in self.engine.observations))

    @covers(
        {"id": "failure:954a44ebe2d1", "description": "invalid: the candidate does not conform to requirement_candidate (missing, empty or mistyped property, invalid id, expected_results empty, an association that is not an element_ref of an admitted kind, semantic that is not a nested object of short values)."},
    )
    async def test_invalid_candidate(self):
        invalid = [None, self.candidate(id="Bad/Name"), self.candidate(context="/elsewhere"), self.candidate(evocation=""),
                   self.candidate(associations=[{"ctx_id": "/root", "element_kind": "invalid", "name": "x"}]),
                   self.candidate(semantic={"bad": "x" * 121})]
        invalid.append(self.candidate(requirement=dict(self.candidate()["requirement"], expected_results=[])))
        for candidate in invalid:
            with self.subTest(candidate=str(candidate)[:100]):
                result = await self.response({"candidate": candidate})
                self.assertEqual((result["status"], result["error"]["code"]), ("error", "invalid"))
