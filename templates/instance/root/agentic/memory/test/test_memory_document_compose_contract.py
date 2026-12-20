from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class MemoryDocumentComposeContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = '/root/agentic/memory/memory.document.compose'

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
        {"id": "morphing:ac46f7383509", "description": "A valid candidate becomes the descriptor and substance of one memory Document."},
        {"id": "invariants:78f0a69735fc", "description": "The architectural fields (brique, objective.memory.state, associated_element_id, candidate_hash) are built by memory.document.compose, never taken from the candidate."},
    )
    async def test_canonical_document_and_substance(self):
        candidate = self.candidate()
        before = self.engine.snapshot()
        result = await self.call({"candidate": dict(candidate, brique={"kind": "matter"}, state="forged", associated_element_id=["forged"])})
        descriptor = result["descriptor"]
        branch = descriptor["objective"]["memory"]
        self.assertEqual(descriptor["brique"], {"kind": "document", "file": "document/lesson.memory", "ref": ""})
        self.assertEqual(branch["state"], "pending")
        self.assertEqual(branch["associated_element_id"], ["ctx:/root/example:capacity:example.run", "ctx:/root/example:matter:record"])
        self.assertEqual(branch["meaning"], candidate["semantic"])
        self.assertEqual(branch["candidate_hash"], result["candidate_hash"])
        self.assertEqual(len(result["candidate_hash"]), 64)
        self.assertEqual(result["substance"], {key: candidate[key] for key in ("evocation", "description", "experience")})
        self.assertEqual(branch["revises_memory_id"], ["ctx:/root/example:document:earlier"])
        candidate["associations"].reverse()
        self.assertEqual(await self.call({"candidate": candidate}), result)
        self.assertEqual(self.engine.snapshot(), before)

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
