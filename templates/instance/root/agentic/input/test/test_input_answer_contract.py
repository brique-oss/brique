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
journal_message = _support.journal_message


INSTANCE_ROOT = Path(__file__).resolve().parents[3]


class InputAnswerMissingInputsContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = '/root/agentic/input/input.answer'
    MATTER_CONTEXT = "/root/agentic"

    @covers({"id": "failure:8b69802e1c92", "description": "Fails with an invalid request when continuity_id, request_id or answer is missing, or when the answer does not suit the kind of the request."}, capacity="/root/agentic/input/input.answer")
    async def test_missing_required_inputs_are_invalid(self):
        response = await self.response({})
        self.assertEqual((response['status'], response['error']['code']), ('error', 'invalid'))


class InputAnswerContract(ConfiguredWrapperContract):
    INSTANCE_ROOT = INSTANCE_ROOT
    CAPACITY_REF = "/root/agentic/input/input.answer"
    MATTER_CONTEXT = "/root/agentic"

    async def configure_experiment(self):
        await configure_experiment(self)

    async def seed_request(self, answer_kind="text", choices=None, closed=False):
        await self.wrapper.call("/root/agentic/continuity/continuity.create", {
            "continuity_id": "c1", "pilot_ref": {"context": "/root/agentic", "matter_id": "pilot_default"}, "initial_intention": "goal",
        })
        journal = self.engine.matters[("/root/agentic", "journal_c1")]["lines"]
        request = {
            "event": "input_request", "request_id": "r1", "question": "Which order?",
            "answer_kind": answer_kind, "choices": choices or [], "expires_at": "2099-01-01T00:00:00Z",
        }
        journal.append(journal_message(2, "input_request_r1", "event", request, sender="continuity:c1"))
        if closed:
            journal.append(journal_message(3, "input_closed_r1", "event", {
                "event": "input_closed", "request_id": "r1", "reason": "timeout", "closed_at": "2026-01-01T00:00:00Z",
            }, sender="continuity:c1"))
        await self.engine.stop_wrapper(self.wrapper)
        self.wrapper = await self.engine.launch_wrapper(self.INSTANCE_ROOT, self.CAPACITY_REF)

    @covers(
        {"id": "morphing:f80f7834c2ed", "description": "An answer of a person becomes the response of an open request."},
        {"id": "invariants:130ba820e953", "description": "The answer is validated against the kind of the request: text must be non-empty, choice must be exactly one of the choices, confirm must be yes or no; an invalid answer is refused and the request stays open."},
        {"id": "invariants:c1432a89bb5f", "description": "The first valid answer closes the request: one input_response line carrying the answer is written, and the input.request that waits for it goes on."},
        {"id": "invariants:715a0a0d545c", "description": "input.answer writes only the input_response line."},
        {"id": "success:abe455622801", "description": "The request is answered and the waiting capacity can answer its own intention."},
    )
    async def test_first_valid_answer_appends_only_one_response_line(self):
        await self.seed_request(answer_kind="choice", choices=["red", "blue"])
        before_state = {key: value for key, value in self.engine.matters.items() if key != ("/root/agentic", "journal_c1")}
        before_lines = len(self.engine.matters[("/root/agentic", "journal_c1")]["lines"])
        for bad in ("green", "", None, 3):
            answer = await self.response({"continuity_id": "c1", "request_id": "r1", "answer": bad})
            self.assertEqual((answer["status"], answer["error"]["code"]), ("error", "invalid"))
            self.assertEqual(len(self.engine.matters[("/root/agentic", "journal_c1")]["lines"]), before_lines)
        result = await self.call({"continuity_id": "c1", "request_id": "r1", "answer": "blue"})
        self.assertEqual(result, {"request_id": "r1", "answered": True})
        lines = self.engine.matters[("/root/agentic", "journal_c1")]["lines"]
        self.assertEqual(len(lines), before_lines + 1)
        self.assertEqual(lines[-1]["content"]["event"], "input_response")
        self.assertEqual(lines[-1]["content"]["answer"], "blue")
        self.assertEqual({key: value for key, value in self.engine.matters.items() if key != ("/root/agentic", "journal_c1")}, before_state)

    @covers({"id": "invariants:d1b4a560c12f", "description": "The same answer again gives the same result and writes nothing more; another answer to an already answered request is refused (reason already_answered)."})
    async def test_same_answer_is_idempotent_and_different_answer_is_refused(self):
        await self.seed_request()
        params = {"continuity_id": "c1", "request_id": "r1", "answer": "first"}
        first = await self.call(params)
        count = len(self.engine.matters[("/root/agentic", "journal_c1")]["lines"])
        self.assertEqual(await self.call(params), first)
        self.assertEqual(len(self.engine.matters[("/root/agentic", "journal_c1")]["lines"]), count)
        other = await self.response({**params, "answer": "second"})
        self.assertEqual((other["status"], other["error"]["code"], other["error"]["details"]["reason"]), ("error", "refused", "already_answered"))

    @covers({"id": "invariants:f17a949b0850", "description": "A closed request cannot be answered (refused, reason closed)."})
    async def test_closed_request_is_refused(self):
        await self.seed_request(closed=True)
        answer = await self.response({"continuity_id": "c1", "request_id": "r1", "answer": "late"})
        self.assertEqual((answer["status"], answer["error"]["code"], answer["error"]["details"]["reason"]), ("error", "refused", "closed"))

    @covers(
        {"id": "failure:8b69802e1c92", "description": "Fails with an invalid request when continuity_id, request_id or answer is missing, or when the answer does not suit the kind of the request."},
        {"id": "failure:9998e82ecd77", "description": "Fails not found when the continuity has no such request."},
    )
    async def test_malformed_and_unknown_requests_fail_explicitly(self):
        await self.seed_request()
        for params in (
            {"continuity_id": "c1", "request_id": "", "answer": "x"},
            {"continuity_id": "c1", "request_id": "r1"},
            {"continuity_id": "", "request_id": "r1", "answer": "x"},
        ):
            self.assertEqual((await self.response(params))["error"]["code"], "invalid")
        unknown = await self.response({"continuity_id": "c1", "request_id": "ghost", "answer": "x"})
        self.assertEqual((unknown["status"], unknown["error"]["code"]), ("error", "not_found"))
