# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

import asyncio
import os
import unittest
from types import SimpleNamespace
from unittest import mock

from wrapper import duration
from wrapper.execution import CapacityExecutor
from wrapper.models import CapacityBinding
from wrapper.registry import RuntimeRegistry
from wrapper.router import MessageRouter
from wrapper.runtime import WrapperRuntime


def runtime_serving(context: str, **capacities):
    """A runtime reduced to what routing a capacity call needs; what it sends is recorded."""
    registry = RuntimeRegistry(SimpleNamespace())
    registry.capacity_bindings = {(context, name): CapacityBinding(context, name, symbol) for name, symbol in capacities.items()}
    sent: list[dict] = []
    events: list[tuple] = []

    async def send(message):
        sent.append(message["response"])

    runtime = SimpleNamespace(
        registry=registry,
        transit=SimpleNamespace(release=lambda *_a, **_k: None),
        transport=SimpleNamespace(send=send),
        send_message=send,
        wrapper_name="w",
        target_context=lambda intention: context,
        wrapper_identity=lambda: {"id": "w", "kind": "wrapper"},
        response_from_context=lambda intention: context,
        log_event=lambda event, **fields: events.append((event, fields)),
    )
    runtime.capacity_executor = CapacityExecutor(runtime)
    runtime.router = MessageRouter(runtime)
    runtime.notify_running = lambda: WrapperRuntime.notify_running(runtime)
    return runtime, sent, events


def intention(intention_id: str, cap: str) -> dict:
    return {"intention_id": intention_id, "to": {"context": "@wrapper_w:/sub", "cap": cap, "type": "user"},
            "from": {"context": "/root/caller", "cap": "c", "type": "user"}, "params": {}}


class MaximumDuration(unittest.IsolatedAsyncioTestCase):
    """A capacity bounds its own run (Wrapper.md §9.1)."""

    def setUp(self):
        duration.reset()
        self.addCleanup(duration.reset)

    async def test_a_capacity_past_its_maximum_duration_is_answered_timeout_once_and_cancelled(self):
        cancelled = asyncio.Event()

        async def slow(_params):
            try:
                while True:      # says running every 20 ms
                    await runtime.notify_running()
                    await asyncio.sleep(0.02)
            except asyncio.CancelledError:
                cancelled.set()
                raise

        async def quick(_params):
            return {"ok": True}

        runtime, sent, _ = runtime_serving("sub", **{"py.slow": slow, "py.quick": quick})
        with mock.patch.dict(os.environ, {"BRIQUE_CAPACITY_MAX_DURATION_MS": '{"sub/py.slow": 150, "bad": "x"}'}):
            await asyncio.wait_for(runtime.router.route_capacity(intention("slow", "py.slow"), "py.slow"), 3)
        self.assertTrue(cancelled.is_set(), "the task of the capacity was not cancelled")
        finals = [response for response in sent if response["status"] != "running"]
        self.assertEqual(len(finals), 1, sent)
        self.assertEqual(finals[0]["error"]["code"], "timeout")
        self.assertEqual(finals[0]["error"]["details"], {"reason": "max_duration_exceeded"})
        self.assertIs(sent[-1], finals[0], "a running followed the final answer")

        await runtime.router.route_capacity(intention("quick", "py.quick"), "py.quick")
        self.assertEqual((sent[-1]["intention_id"], sent[-1]["status"]), ("quick", "ok"))

    async def test_a_result_returned_after_the_timeout_is_dropped(self):
        async def stubborn(_params):
            try:
                await asyncio.sleep(10)
            except asyncio.CancelledError:
                await runtime.notify_running()      # the call is over: nothing leaves
                return {"late": True}               # ignores its cancellation

        runtime, sent, events = runtime_serving("sub", **{"py.stubborn": stubborn})
        with mock.patch.dict(os.environ, {"BRIQUE_CAPACITY_MAX_DURATION_MS": '{"sub/py.stubborn": 100}'}):
            await asyncio.wait_for(runtime.router.route_capacity(intention("s", "py.stubborn"), "py.stubborn"), 3)
        self.assertEqual([response["status"] for response in sent], ["error"])
        self.assertEqual(events, [("late_result_dropped", {"intention_id": "s", "capacity": "py.stubborn"})])

    def test_the_maximum_duration_comes_from_the_engine_or_the_default(self):
        with mock.patch.dict(os.environ, {"BRIQUE_CAPACITY_MAX_DURATION_MS": '{"finance/invoice.check": 1800000, "solve": 0, "x": -5, "y": "7", "z": true}'}):
            os.environ.pop("BRIQUE_MAX_DURATION_MS", None)
            self.assertEqual(duration.max_duration_s("/finance/", "invoice.check"), 1800)
            for name in ("solve", "x", "y", "z", "other"):
                self.assertEqual(duration.max_duration_s("", name), 120, name)
        self.assertEqual(duration.capacity_durations("not json"), {})

    def test_an_awaited_call_is_given_up_after_the_silence_setting(self):
        with mock.patch.dict(os.environ, {"BRIQUE_CALL_SILENCE_MS": "250"}):
            self.assertEqual(duration.call_silence_s(), 0.25)
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("BRIQUE_CALL_SILENCE_MS", None)
            self.assertEqual(duration.call_silence_s(), 10)


if __name__ == "__main__":
    unittest.main()
