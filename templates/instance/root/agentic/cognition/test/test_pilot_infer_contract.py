from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class PilotInferMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/cognition/pilot.infer'
    MATTER_CONTEXT = "/root/agentic"

    @covers({"id": "failure:10a1b7bdf6e4", "description": "Fails when a required input is missing or malformed."}, capacity="/root/agentic/cognition/pilot.infer")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class PilotInferContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/cognition/pilot.infer"
    MATTER_CONTEXT = "/root/agentic"
    OUTPUT_SCHEMA = {
        "type": "object",
        "properties": {"verdict": {"type": "string", "enum": ["ok", "risk"]}, "why": {"type": "string"}},
        "required": ["verdict", "why"],
        "additionalProperties": False,
    }

    async def configure_experiment(self):
        pilot_descriptor = {
            "objective": {"name": "pilot_default", "type": "pilot_definition"},
            "functional": {"format": "json", "schema_ref": "/root/agentic/pilot/schema/pilot_definition_data"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        framework_descriptor = {
            "objective": {"name": "pilot_framework", "type": "framework"},
            "functional": {"format": "text"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create("pilot_default", pilot_descriptor, {
            "id": "pilot_default", "prompt": "Pilot", "model": {"provider": "fake", "model": "m"},
            "parameters": {}, "default_projection": {}, "known_capacities": [], "rules": [],
            "limits": {"context_tokens": 4096, "max_inferences_per_message": 8},
        }, context="/root/agentic")
        await self.port.matter_create("pilot_framework", framework_descriptor, "FRAMEWORK TEXT", context="/root/agentic/prompt")
        revision = self.engine.next_revision()
        self.engine.structures[("/root/agentic", "continuities")] = {
            "functional": {"items": []}, "brique": {"revision": revision}, "revision": revision,
        }
        self.requests = []
        self.answer = {"verdict": "ok", "why": "fine"}

    def bind_dependencies(self):
        async def activate(_port, _params):
            return {}

        async def project(_port, params):
            return await self.wrapper.call("/root/agentic/continuity/continuity.project", params)

        async def mailbox_send(_port, params):
            return await self.wrapper.call("/root/agentic/mailbox/mailbox.send", params)

        async def llm(_port, params):
            self.requests.append(params["request"])
            answer = self.answer(params["request"]) if callable(self.answer) else self.answer
            if isinstance(answer, BaseException):
                raise answer
            return {"response": {"output": {"format": "json", "content": answer}, "usage": {"input_tokens": 321, "output_tokens": 9}}}

        self.engine.substitute("/root/agentic/runtime/pilot.activate", activate)
        self.engine.substitute("/root/agentic/continuity/continuity.project", project)
        self.engine.substitute("/root/agentic/mailbox/mailbox.send", mailbox_send)
        self.engine.substitute("/root/llm/infer", llm)

    async def seed(self):
        self.bind_dependencies()
        await self.wrapper.call("/root/agentic/continuity/continuity.create", {
            "continuity_id": "c1", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"},
            "initial_intention": "goal",
        })
        await self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": "c1", "message": {"id": "m1", "from": "user:1", "kind": "user", "content": "hello"},
        })
        mailbox = self.content("mailbox")
        mailbox["entries"][0].update(status="claimed", claimed_by="R1")
        self.content("runtime").update(status="running", run_id="R1", current_message_id="m1")

    def content(self, matter_id):
        return self.engine.matters[("/root/agentic", f"{matter_id}_c1")]["content"]

    def journal(self):
        return self.engine.matters[("/root/agentic", "journal_c1")]["lines"]

    async def infer(self, **overrides):
        params = {
            "continuity_id": "c1", "run_id": "R1", "step": "analyse",
            "instructions": "Analyse the order.", "output_schema": self.OUTPUT_SCHEMA,
            "model": {"provider": "fake", "model": "m", "parameters": {"max_output_tokens": 100}},
        }
        params.update(overrides)
        return await self.call(params)

    @covers(
        {"id": "morphing:c2a188b3ec0e", "description": "A prompt (a text, or an ordered list of texts, JSON values and Matters) and an output schema become the structured output of a model, recorded in the continuity."},
        {"id": "invariants:c39a12a3152a", "description": "A step is identified by its message, name, prompt, output schema and model: the same step is the same inference."},
        {"id": "invariants:aa30f7dd1bf8", "description": "A step already completed in the journal is returned without calling the model and adds nothing to the journal. A resumed recorded step reuses its recorded model selection."},
        {"id": "invariants:fdecb28b0065", "description": "The prompt is recorded before the model is asked and the completion after its output is validated; both have deterministic identifiers, so a repeated call is an idempotent retry."},
        {"id": "success:34b231091bad", "description": "The response carries the validated output, the usage reported by the provider, the step name and whether the step was replayed."},
    )
    async def test_step_is_recorded_then_replayed_by_deterministic_identity(self):
        await self.seed()
        seen = []

        def observe(_request):
            seen.append([line["kind"] for line in self.journal()])
            return {"verdict": "ok", "why": "fine"}

        self.answer = observe
        first = await self.infer()
        self.assertEqual(seen, [["framework", "user", "prompt"]])
        self.assertEqual((first["output"], first["usage"]["input_tokens"], first["step"], first["replayed"]), ({"verdict": "ok", "why": "fine"}, 321, "analyse", False))
        prompt, completion = self.journal()[-2:]
        self.assertTrue(prompt["id"].startswith("prompt_c1_") and completion["id"].startswith("completion_c1_"))
        self.assertEqual(completion["correlation"]["causation_id"], prompt["id"])
        before = self.engine.snapshot()
        replay = await self.infer()
        self.assertEqual((replay["replayed"], replay["output"]), (True, first["output"]))
        self.assertEqual((len(self.requests), self.engine.snapshot()), (1, before))
        await self.infer(step="another")
        self.assertEqual(len(self.requests), 2)

    @covers(
        {"id": "invariants:5b8a72187381", "description": "Only the run that owns the continuity may infer for it."},
        {"id": "failure:10a1b7bdf6e4", "description": "Fails when a required input is missing or malformed."},
        {"id": "failure:13847d10df30", "description": "Fails when the continuity does not exist."},
        {"id": "failure:fa2f9276bf39", "description": "Fails when run_id is not the run owning the continuity."},
    )
    async def test_validation_and_run_ownership_precede_every_effect(self):
        await self.seed()
        before = self.engine.snapshot()
        for params, code in (
            ({}, "invalid"),
            ({"continuity_id": "ghost", "run_id": "R1", "step": "x", "instructions": "x", "output_schema": self.OUTPUT_SCHEMA}, "not_found"),
            ({"continuity_id": "c1", "run_id": "R2", "step": "x", "instructions": "x", "output_schema": self.OUTPUT_SCHEMA}, "refused"),
        ):
            result = await self.response(params)
            self.assertEqual((result["status"], result["error"]["code"]), ("error", code))
        self.assertEqual((self.engine.snapshot(), self.requests), (before, []))

    @covers(
        {"id": "invariants:0d5a0beef400", "description": "A prompt given as lists is assembled as is: the Matters of prompt_matters (each its substance read as text) and the parts of prompt_parts (a text as it is, any other JSON value as compact JSON with its keys in order), each list in the order given, the two in the order prompt_order asks, a blank line between all of them; nothing else is interpreted, extracted or rewritten."},
        {"id": "invariants:6a0b16828f2e", "description": "The prompt of a step is the text that was sent, however it was given: identification and the journal use that text, not the references, so a changed Matter is a new step and the journal keeps what was really asked."},
        {"id": "failure:daff8ec504fc", "description": "Fails when the prompt is given twice or not at all, when a list is malformed, when both lists are given without prompt_order, when input is given (the data of a step is a part of its prompt), or when a Matter of prompt_matters does not exist or is empty; nothing is recorded and the model is not asked."},
    )
    async def test_prompt_parts_and_matters_are_canonical_text_and_malformed_forms_do_nothing(self):
        await self.seed()
        text_descriptor = {
            "objective": {"name": "prompt", "type": "prompt"}, "functional": {"format": "text"},
            "brique": {"substance_mode": "brique", "substance_type": "text"},
        }
        await self.port.matter_create("tone", text_descriptor, "Matter text.\n", context="/root/agentic/pilot")
        slot = {"@matter": {"prompt_matters": [{"context": "/root/agentic/pilot", "id": "tone"}]}}
        parts = ["First.", {"b": 1, "a": [1, "é"]}, True]
        out = await self.infer(instructions=None, prompt_parts=parts, prompt_order="parts_first", **slot)
        self.assertFalse(out["replayed"])
        assembled = 'First.\n\n{"a":[1,"é"],"b":1}\n\ntrue\n\nMatter text.\n'
        self.assertEqual(self.requests[-1]["messages"][0]["content"], assembled)
        prompt = [line for line in self.journal() if line["kind"] == "prompt"][-1]
        self.assertEqual(prompt["content"]["instructions"], assembled)
        self.assertNotIn("prompt_parts", str(prompt))
        replay = await self.infer(instructions=assembled)
        self.assertTrue(replay["replayed"])
        self.engine.matters[("/root/agentic/pilot", "tone")]["content"] = "Changed."
        changed = await self.infer(instructions=None, prompt_parts=parts, prompt_order="parts_first", **slot)
        self.assertFalse(changed["replayed"])
        self.assertEqual(len(self.requests), 2)

        before = self.engine.snapshot()
        calls = len(self.requests)
        bad = (
            {"instructions": "x", "prompt_parts": ["y"]},
            {"instructions": None},
            {"instructions": None, "prompt_parts": []},
            {"instructions": None, "prompt_parts": ["x"], "input": {"x": 1}},
            {"instructions": None, "prompt_parts": ["x"], **slot},
            {"instructions": None, "@matter": {"prompt_matters": [{"context": "/root/agentic/pilot", "id": "ghost"}]}},
        )
        for extra in bad:
            answer = await self.response({
                "continuity_id": "c1", "run_id": "R1", "step": "bad", "output_schema": self.OUTPUT_SCHEMA,
                "model": {"provider": "fake", "model": "m"}, **extra,
            })
            self.assertEqual(answer["status"], "error")
            self.assertEqual((self.engine.snapshot(), len(self.requests)), (before, calls))

    @covers(
        {"id": "invariants:13d2ea288f05", "description": "The output is validated against output_schema; an invalid output is refused and recorded as an error, never as a completion."},
        {"id": "invariants:e849faeb68f1", "description": "The number of prompts of one message is bounded; beyond the bound the step is refused."},
        {"id": "invariants:c505b1d10cbb", "description": "An output_schema must be sendable to a strict structured-output provider (closed objects, bounded optional and union parameters); otherwise it is refused before any model call."},
        {"id": "failure:e43c81cd6bf3", "description": "Fails when output_schema cannot be sent to a structured-output provider."},
        {"id": "failure:95414887de8d", "description": "Fails when the message already used its allowed inferences."},
        {"id": "failure:ff899459c037", "description": "Fails when the model output does not conform to output_schema."},
        {"id": "failure:9373079eb157", "description": "Fails when the model provider fails; nothing is recorded as completed."},
        {"id": "failure:e3ac89884159", "description": "Fails explicitly with a concurrency failure when the bounded retries on revision conflict are exhausted."},
    )
    async def test_schema_output_provider_bound_and_conflict_failures_are_explicit(self):
        await self.seed()
        calls = len(self.requests)
        open_schema = {"type": "object", "properties": {"a": {"type": "string"}}}
        answer = await self.response({
            "continuity_id": "c1", "run_id": "R1", "step": "bad-schema", "instructions": "x",
            "output_schema": open_schema, "model": {"provider": "fake", "model": "m"},
        })
        self.assertEqual((answer["status"], answer["error"]["code"], len(self.requests)), ("error", "invalid", calls))

        self.answer = {"verdict": "maybe", "why": 3}
        invalid = await self.response({
            "continuity_id": "c1", "run_id": "R1", "step": "invalid-output", "instructions": "x",
            "output_schema": self.OUTPUT_SCHEMA, "model": {"provider": "fake", "model": "m"},
        })
        self.assertEqual((invalid["status"], invalid["error"]["code"]), ("error", "invalid"))
        kinds = [line["kind"] for line in self.journal()]
        self.assertIn("error", kinds)
        self.assertNotIn("completion", kinds)

        self.answer = FakeEngineError("unavailable", "provider down", {"reason": "provider"})
        failed = await self.response({
            "continuity_id": "c1", "run_id": "R1", "step": "provider", "instructions": "x",
            "output_schema": self.OUTPUT_SCHEMA, "model": {"provider": "fake", "model": "m"},
        })
        self.assertEqual((failed["status"], failed["error"]["code"]), ("error", "unavailable"))
        self.assertFalse(any(line["kind"] == "completion" and line["content"]["step"] == "provider" for line in self.journal()))

        self.answer = {"verdict": "ok", "why": "fine"}
        already_used = len([line for line in self.journal() if line["kind"] == "prompt"])
        limit = already_used + 2
        await self.infer(step="limit-1", max_inferences=limit)
        await self.infer(step="limit-2", max_inferences=limit)
        bounded_before = self.engine.snapshot()
        bounded = await self.response({
            "continuity_id": "c1", "run_id": "R1", "step": "limit-3", "instructions": "x",
            "output_schema": self.OUTPUT_SCHEMA, "model": {"provider": "fake", "model": "m"}, "max_inferences": limit,
        })
        self.assertEqual((bounded["status"], bounded["error"]["code"], self.engine.snapshot()), ("error", "refused", bounded_before))

        # A fresh continuity isolates the guarded append exhaustion from the earlier recorded prompts.
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        self.bind_dependencies()
        self.engine.inject("matter.append", "/root/agentic/journal_c1", FakeEngineError("refused", "race", {"reason": "line_count_mismatch"}), times=12)
        conflicted = await self.response({
            "continuity_id": "c1", "run_id": "R1", "step": "conflict", "instructions": "x",
            "output_schema": self.OUTPUT_SCHEMA, "model": {"provider": "fake", "model": "m"},
        })
        self.assertEqual((conflicted["status"], conflicted["error"]["code"], conflicted["error"]["details"]["reason"]), ("error", "conflict", "concurrency_failure"))

    @covers(
        {"id": "invariants:9767a9ec7ef6", "description": "Without projection the step sees only its prompt; with projection it also sees the requested view of the journal."},
        {"id": "invariants:2695acc3b83e", "description": "The inference_measured event is written only by a step whose context contains the projection."},
        {"id": "invariants:4b0509b758cc", "description": "When the provider reports the usage, the inference_measured event also carries the breakdown, each field only if known: cache_read_tokens, cache_creation_tokens, uncached_input_tokens (input_tokens minus the two, never negative, absent when the provider says nothing of the cache), output_tokens, model, duration_ms and window_tokens (limits.context_tokens of the pilot when given). input_tokens keeps meaning the total context."},
        {"id": "invariants:5f9a828c6864", "description": "The request sent to the model is a transit value. The journal keeps the assembled prompt, the resolved provider and model, and the step completion."},
    )
    async def test_projection_controls_context_and_measurement_without_persisting_the_request(self):
        await self.seed()
        await self.infer(step="without-view")
        self.assertEqual(self.requests[-1]["messages"][0]["content"], "Analyse the order.")
        self.assertFalse(any(
            isinstance(line.get("content"), dict) and line["content"].get("event") == "inference_measured"
            for line in self.journal()
        ))

        async def measured(_port, params):
            self.requests.append(params["request"])
            return {"response": {
                "output": {"format": "json", "content": {"verdict": "ok", "why": "measured"}},
                "usage": {"input_tokens": 1000, "cached_input_tokens": 700, "cache_creation_input_tokens": 200, "output_tokens": 30},
                "resolved": {"provider": "fake", "model": "m-2"}, "duration_ms": 1234,
            }}

        self.engine.substitute("/root/llm/infer", measured)
        await self.infer(step="with-view", projection={"include_kinds": ["user"]})
        sent = self.requests[-1]["messages"]
        self.assertEqual(
            [(item["role"], item["content"]) for item in sent],
            [("system", "FRAMEWORK TEXT"), ("user", "hello"), ("user", "Analyse the order.")],
        )
        measure = next(line["content"] for line in reversed(self.journal()) if (line.get("content") or {}).get("event") == "inference_measured")
        self.assertEqual(measure, {
            "event": "inference_measured", "input_tokens": 1000, "message_id": "m1",
            "cache_read_tokens": 700, "cache_creation_tokens": 200, "uncached_input_tokens": 100,
            "output_tokens": 30, "model": "fake/m-2", "duration_ms": 1234, "window_tokens": 4096,
        })
        persisted = self.engine.snapshot()
        self.assertNotIn("continuity_projection", persisted)
        self.assertNotIn('"metadata"', persisted)
        prompt = [line for line in self.journal() if line["kind"] == "prompt"][-1]
        self.assertEqual(set(prompt["content"]), {"step", "instructions", "model"})

    @covers(
        {"id": "invariants:c20be8557c64", "description": "A content is written as is in its journal line, whatever its size, with no carrying by reference; the returned output is always the whole value."},
        {"id": "invariants:7a51a40b4b3c", "description": "Prompt and completion are history only: they have no mailbox entry and never wake the continuity."},
    )
    async def test_large_prompt_and_output_remain_whole_history_lines_only(self):
        await self.seed()
        mailbox_before = list(self.content("mailbox")["entries"])
        large_part = {"order": "x" * 300_000}
        large_output = {"verdict": "ok", "why": "y" * 300_000}
        self.answer = large_output
        result = await self.infer(
            step="large", instructions=None, prompt_parts=["Analyse.", large_part],
        )
        self.assertEqual(result["output"], large_output)
        prompt = next(line for line in self.journal() if line["kind"] == "prompt")
        completion = next(line for line in self.journal() if line["kind"] == "completion")
        self.assertEqual(prompt["content"]["instructions"], 'Analyse.\n\n{"order":"' + ("x" * 300_000) + '"}')
        self.assertEqual(completion["content"]["output"], large_output)
        self.assertEqual(self.content("mailbox")["entries"], mailbox_before)
        leases = [item for item in self.engine.observations if item.get("kind") == "append_lease_committed"]
        self.assertGreaterEqual(len(leases), 2)

    @covers(
        {"id": "invariants:526c4855ac76", "description": "Every write to a mutable Matter carries expected_revision, read just before the write."},
        {"id": "invariants:7030f738821e", "description": "Mutations of the Matters of one continuity are serialized by short critical-section locks indexed by continuity_id."},
        {"id": "invariants:5e37124dae7b", "description": "From the reading of the projection to the writing of the completion the step holds the inference window of the continuity: no other line is written between its prompt and its completion, and no other inference runs for the continuity. A replayed step takes none."},
    )
    async def test_inference_window_keeps_step_contiguous_and_replay_takes_no_window(self):
        await self.seed()
        await self.infer(step="replayable")
        entered, release = asyncio.Event(), asyncio.Event()

        async def slow(_port, params):
            self.requests.append(params["request"])
            entered.set()
            await release.wait()
            return {"response": {"output": {"format": "json", "content": {"verdict": "ok", "why": "slow"}}, "usage": {"input_tokens": 1}}}

        self.engine.substitute("/root/llm/infer", slow)
        active = asyncio.create_task(self.infer(step="held", projection={}))
        await asyncio.wait_for(entered.wait(), 2)
        replay = await asyncio.wait_for(self.infer(step="replayable"), 1)
        self.assertTrue(replay["replayed"])
        outsider = asyncio.create_task(self.wrapper.call("/root/agentic/mailbox/mailbox.send", {
            "continuity_id": "c1", "message": {
                "id": "outside", "from": "tool:1", "kind": "capacity_response",
                "content": {"response": {"status": "ok"}}, "correlation": {"intention_id": "none"},
            },
        }))
        for _ in range(100):
            if any(entry["message_id"] == "outside" for entry in self.content("mailbox")["entries"]):
                break
            await asyncio.sleep(0.01)
        await asyncio.sleep(0.04)
        self.assertFalse(outsider.done())
        held_prompt = next(line for line in self.journal() if line["kind"] == "prompt" and line["content"]["step"] == "held")
        self.assertNotIn("outside", [line["id"] for line in self.journal()])
        release.set()
        await asyncio.wait_for(asyncio.gather(active, outsider), 3)
        ids = [line["id"] for line in self.journal()]
        held_completion = next(line for line in self.journal() if line["kind"] == "completion" and line["content"]["step"] == "held")
        self.assertLess(ids.index(held_prompt["id"]), ids.index(held_completion["id"]))
        self.assertLess(ids.index(held_completion["id"]), ids.index("outside"))
        guarded = [item for item in self.engine.observations if item.get("kind") == "matter_write"]
        self.assertTrue(all(item.get("expected_revision") is not None for item in guarded))
