from __future__ import annotations

import asyncio
import os
from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers
from capacity_validation.fake_engine import FakeEngineError

import importlib.util

_support_path = Path(__file__).resolve().parents[2] / "test" / "_agentic_contract_support.py"
_support_spec = importlib.util.spec_from_file_location("_agentic_contract_support", _support_path)
_support = importlib.util.module_from_spec(_support_spec)
_support_spec.loader.exec_module(_support)
configure_experiment = _support.configure_experiment


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class InputRequestMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/input/input.request'
    MATTER_CONTEXT = "/root/agentic"

    @covers({"id": "failure:e4f093daf27b", "description": "Fails with an invalid request when continuity_id or question is missing or empty, answer_kind is unknown, choices is missing for a choice or given for another kind, timeout_s is not a positive number, or request_id is empty."}, capacity="/root/agentic/input/input.request")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class InputRequestContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/input/input.request"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        await configure_experiment(self)

    async def seed_continuity(self):
        await self.wrapper.call("/root/agentic/continuity/continuity.create", {
            "continuity_id": "c1", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"}, "initial_intention": "goal",
        })

    async def wait_for_event(self, event, count=1):
        for _ in range(300):
            matter = self.engine.matters.get(("/root/agentic", "journal_c1"), {})
            found = [line for line in matter.get("lines", []) if line.get("kind") == "event" and line.get("content", {}).get("event") == event]
            if len(found) >= count:
                return found
            await asyncio.sleep(0.01)
        self.fail(f"event {event} was not written")

    def request_params(self, **extra):
        params = {"continuity_id": "c1", "question": "Which order?", "request_id": "r1", "timeout_s": 3}
        params.update(extra)
        return params

    @covers(
        {"id": "morphing:ee75b9dcec06", "description": "A question about a continuity becomes an open request that a person answers; the answer of the person becomes the answer of the call."},
        {"id": "invariants:4256847626c0", "description": "The request is a line of kind event, event input_request, in the journal of the continuity that asks, written by this capacity and never by the model."},
        {"id": "invariants:a50609b0eec9", "description": "The answer of the call is the answer of the person given through input.answer: the call waits for it like any awaited capacity, acknowledging itself as running at regular intervals and giving back its execution slot while it waits."},
        {"id": "invariants:7589e6327c22", "description": "A request is open until an input_response or an input_closed line carries its request_id; if both exist, the first written in the journal wins."},
        {"id": "invariants:2134feab6c05", "description": "input.request writes only lines of the journal of the continuity that asks."},
        {"id": "success:f1fe94b3aa1f", "description": "The call answers with the answer of the person, valid for the kind asked."},
    )
    async def test_request_waits_for_input_answer_and_only_writes_journal_lines(self):
        await self.seed_continuity()
        other_state = {key: value for key, value in self.engine.matters.items() if key != ("/root/agentic", "journal_c1")}
        waiting = asyncio.create_task(self.call(self.request_params(answer_kind="choice", choices=["red", "blue"])))
        requests = await self.wait_for_event("input_request")
        self.assertFalse(waiting.done())
        self.assertEqual((requests[0]["content"]["request_id"], requests[0]["content"]["answer_kind"]), ("r1", "choice"))
        answered = await self.wrapper.call("/root/agentic/input/input.answer", {"continuity_id": "c1", "request_id": "r1", "answer": "blue"})
        self.assertTrue(answered["answered"])
        result = await asyncio.wait_for(waiting, 2)
        self.assertEqual((result["request_id"], result["answer"]), ("r1", "blue"))
        self.assertEqual({key: value for key, value in self.engine.matters.items() if key != ("/root/agentic", "journal_c1")}, other_state)

    @covers(
        {"id": "invariants:65ed50560dcc", "description": "The same request_id with the same question, kind and choices is the same request: the call again writes nothing twice, and gives the answer at once when the request is already answered."},
        {"id": "invariants:3e69b1fad6d6", "description": "The same request_id with another question, kind or choices is an identity conflict, refused."},
    )
    async def test_request_identity_is_idempotent_and_conflicting_reuse_is_refused(self):
        await self.seed_continuity()
        waiting = asyncio.create_task(self.call(self.request_params()))
        await self.wait_for_event("input_request")
        await self.wrapper.call("/root/agentic/input/input.answer", {"continuity_id": "c1", "request_id": "r1", "answer": "first"})
        self.assertEqual((await waiting)["answer"], "first")
        count = len(self.engine.matters[("/root/agentic", "journal_c1")]["lines"])
        self.assertEqual((await self.call(self.request_params()))["answer"], "first")
        self.assertEqual(len(self.engine.matters[("/root/agentic", "journal_c1")]["lines"]), count)
        conflict = await self.response(self.request_params(question="Another?"))
        self.assertEqual((conflict["status"], conflict["error"]["code"]), ("error", "conflict"))

    @covers(
        {"id": "invariants:65d5c79280ff", "description": "A request lives at most timeout_s (default INPUT_TIMEOUT_S): when it expires an input_closed line with reason timeout is written and the call is refused with reason timeout."},
        {"id": "failure:e13cc8e3bfd2", "description": "Fails refused (reason timeout) when nobody answers in time, refused (reason cancelled) when the continuity is deleted or replaced while it waits, and refused (reason closed) when the request was closed before this call."},
    )
    async def test_timeout_closes_and_refuses_the_request(self):
        await self.seed_continuity()
        answer = await self.response(self.request_params(timeout_s=0.08))
        self.assertEqual((answer["status"], answer["error"]["code"], answer["error"]["details"]["reason"]), ("error", "refused", "timeout"))
        closed = await self.wait_for_event("input_closed")
        self.assertEqual(closed[0]["content"]["reason"], "timeout")

    @covers({"id": "invariants:e8d20a153592", "description": "A request whose continuity is deleted or replaced by its successor while it waits is closed with reason cancelled and the call is refused with reason cancelled."})
    async def test_deletion_while_waiting_cancels_the_request(self):
        await self.seed_continuity()
        waiting = asyncio.create_task(self.call(self.request_params()))
        await self.wait_for_event("input_request")
        await self.wrapper.call("/root/agentic/continuity/continuity.delete", {"continuity_id": "c1"})
        with self.assertRaises(FakeEngineError) as caught:
            await asyncio.wait_for(waiting, 2)
        self.assertEqual((caught.exception.code, caught.exception.details["reason"]), ("refused", "cancelled"))

    @covers({"id": "invariants:eb5a3ffbe0a2", "description": "A restart of the wrapper takes the wait away, not the request: the same call again with the same request_id waits again, or gives the answer already given."})
    async def test_request_survives_wrapper_restart(self):
        await self.seed_continuity()
        first_wait = asyncio.create_task(self.call(self.request_params(timeout_s=5)))
        await self.wait_for_event("input_request")
        await self.engine.stop_wrapper(self.wrapper)
        with self.assertRaises(RuntimeError):
            await first_wait
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)
        resumed = asyncio.create_task(self.call(self.request_params(timeout_s=5)))
        await asyncio.sleep(0.05)
        self.assertFalse(resumed.done())
        await self.wrapper.call("/root/agentic/input/input.answer", {"continuity_id": "c1", "request_id": "r1", "answer": "after restart"})
        self.assertEqual((await asyncio.wait_for(resumed, 2))["answer"], "after restart")
        self.assertEqual(len(await self.wait_for_event("input_request")), 1)

    @covers(
        {"id": "failure:e4f093daf27b", "description": "Fails with an invalid request when continuity_id or question is missing or empty, answer_kind is unknown, choices is missing for a choice or given for another kind, timeout_s is not a positive number, or request_id is empty."},
        {"id": "failure:d06ca9e29a2e", "description": "Fails not found when the continuity does not exist, before anything is written."},
    )
    async def test_malformed_and_unknown_requests_fail_before_writing(self):
        await self.seed_continuity()
        before = self.engine.snapshot()
        bad = (
            self.request_params(question=""), self.request_params(answer_kind="unknown"),
            self.request_params(answer_kind="choice"), self.request_params(choices=["a", "b"]),
            self.request_params(timeout_s=0), self.request_params(request_id=""),
        )
        for params in bad:
            self.assertEqual((await self.response(params))["error"]["code"], "invalid")
            self.assertEqual(self.engine.snapshot(), before)
        missing = await self.response({**self.request_params(), "continuity_id": "ghost"})
        self.assertEqual((missing["status"], missing["error"]["code"]), ("error", "not_found"))
        self.assertEqual(self.engine.snapshot(), before)
