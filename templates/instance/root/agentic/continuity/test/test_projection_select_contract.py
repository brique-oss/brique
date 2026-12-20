from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class ProjectionSelectContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = Path(__file__).resolve().parents[3]
    CAPACITY_REF = "/root/agentic/continuity/projection.select"

    def sources(self):
        def line(identifier, seq, kind, sender="user:1"):
            return {"id": identifier, "seq": seq, "kind": kind, "from": sender, "to": "continuity:c1",
                    "content": "original " + identifier, "correlation": {}, "created_at": "2026-01-01T00:00:00Z"}
        return [["c1", [line("frame", 1, "framework"), line("m1", 2, "user"), line("m2", 3, "summary"), line("m3", 4, "user")]],
                ["other", [line("m4", 1, "user", "user:2")]]]

    async def select(self, **overrides):
        params = {"continuity_id": "c1", "sources": self.sources(), "effective_projection": {}, "budget": None,
                  "sizes": {"m1": 10, "m2": 10, "m3": 10, "other\0m4": 10}}
        params.update(overrides)
        return await self.call(params)

    @covers(
        {"id": "morphing:55d4ea36cc5d", "description": "Authorized source messages become the deterministic subset selected by projection rules and budget."},
        {"id": "invariants:f89525ca780c", "description": "Selection may use explicit kind, origin, destination, seq, correlation, message-id, continuity, and deterministic first/last/all criteria."},
        {"id": "invariants:bb81c254ea80", "description": "Filtering performs no semantic interpretation of content."},
        {"id": "invariants:e33d3950175f", "description": "The relative canonical order of selected messages is preserved."},
        {"id": "invariants:5c68bf249680", "description": "Budget reduction removes or narrows structural selections rather than cognitively summarizing content."},
        {"id": "invariants:8f06a2c5e9eb", "description": "Message text is not blindly truncated mid-content."},
        {"id": "invariants:ee93af615479", "description": "The same input and budget produce the same reduced result."},
        {"id": "invariants:9524fb15ca81", "description": "Framework messages are excluded from the selection; the caller carries its local pinned frame separately."},
        {"id": "invariants:1b1651058fd3", "description": "Summary messages are counted but protected from budget reduction."},
        {"id": "success:91f95fde5779", "description": "A projection selecting no messages is a valid result."},
    )
    async def test_filters_order_budget_and_protection(self):
        sources = self.sources()
        before = self.engine.snapshot()
        result = await self.select(effective_projection={"include_kinds": ["user", "summary"]}, budget=15)
        expected = {"messages": [["c1", [sources[0][1][2]]], ["other", []]], "omitted_count": 3}
        self.assertEqual(result, expected)
        self.assertEqual(await self.select(effective_projection={"include_kinds": ["user", "summary"]}, budget=15), expected)
        self.assertEqual((await self.select(budget=1))["messages"], expected["messages"])
        first = await self.select(effective_projection={"include_kinds": ["user"], "from": "user:1", "selection": "first", "limit": 1})
        self.assertEqual(first["messages"], [["c1", [sources[0][1][1]]], ["other", []]])
        all_messages = await self.select()
        self.assertEqual(all_messages["messages"], [["c1", sources[0][1][1:]], sources[1]])
        self.assertEqual((await self.select(effective_projection={"limit": 0}))["messages"], [["c1", []], ["other", []]])
        self.assertEqual(self.engine.snapshot(), before)
        self.assertFalse(any(item.get("kind", "").startswith("matter_") for item in self.engine.observations))

    @covers(
        {"id": "failure:3a8651f94798", "description": "Invalid source group, projection definition, character budget, or size index is refused."},
    )
    async def test_invalid_selection_parameters(self):
        params = {"continuity_id": "c1", "sources": self.sources(), "effective_projection": {}, "budget": None, "sizes": {}}
        for invalid in ({"sources": "bad"}, {"effective_projection": {"selection": "random"}}, {"budget": 0}, {"sizes": {"m1": -1}}):
            with self.subTest(invalid=invalid):
                response = await self.response(dict(params, **invalid))
                self.assertEqual((response["status"], response["error"]["code"]), ("error", "invalid"))
