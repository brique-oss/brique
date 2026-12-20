from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class RequirementDocumentComposeContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/requirement/requirement.document.compose'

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
        {"id": "morphing:e332df6707c6", "description": "A valid candidate becomes the descriptor and substance of one Requirement Document."},
        {"id": "invariants:4910161a1406", "description": "The architectural fields (brique, objective.requirement.state, status, associated_element_id, candidate_hash) are built by requirement.document.compose, never taken from the candidate."},
        {"id": "invariants:d2fa96295efa", "description": "The meanings are written under objective.requirement.meaning, never under objective.cognition: a missing resource is never advertised as available."},
    )
    async def test_canonical_document_and_substance(self):
        candidate = self.candidate()
        before = self.engine.snapshot()
        result = await self.call({"candidate": dict(candidate, brique={"kind": "matter"}, state="forged", associated_element_id=["forged"])})
        descriptor = result["descriptor"]
        branch = descriptor["objective"]["requirement"]
        self.assertEqual(descriptor["brique"], {"kind": "document", "file": "document/lesson.requirement", "ref": ""})
        self.assertEqual(branch["state"], "pending")
        self.assertEqual(branch["associated_element_id"], ["ctx:/root/example:capacity:example.run", "ctx:/root/example:matter:record"])
        self.assertEqual(branch["meaning"], candidate["semantic"])
        self.assertEqual(branch["candidate_hash"], result["candidate_hash"])
        self.assertEqual(len(result["candidate_hash"]), 64)
        self.assertEqual(result["substance"], {key: candidate[key] for key in ("evocation", "description", "requirement")})
        self.assertEqual(branch["status"], "open")
        self.assertNotIn("cognition", descriptor["objective"])
        candidate["associations"].reverse()
        self.assertEqual(await self.call({"candidate": candidate}), result)
        self.assertEqual(self.engine.snapshot(), before)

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
