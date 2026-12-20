# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""The waits for a key are served in arrival order (FIFO, Wrapper.md section 14.1.4, vector V10)."""

import asyncio
import contextlib
import unittest

from wrapper.scheduler import KeyedLocks


class LockOrderTests(unittest.IsolatedAsyncioTestCase):
    async def test_a_waiting_section_gets_the_key_before_the_holder_asks_again(self) -> None:
        locks = KeyedLocks()
        order: list[str] = []
        waiting = asyncio.Event()

        @contextlib.asynccontextmanager
        async def signal():                  # called just before the section blocks
            waiting.set()
            yield

        held = locks.critical("k")
        await held.__aenter__()

        async def waiter() -> None:
            async with locks.critical("k", yielding=signal):
                order.append("waiter")

        task = asyncio.create_task(waiter())
        await waiting.wait()
        await held.__aexit__(None, None, None)
        async with locks.critical("k"):
            order.append("holder again")
        await task
        self.assertEqual(order, ["waiter", "holder again"])
        self.assertEqual(locks.entries, {})

    async def test_three_waits_are_served_in_arrival_order(self) -> None:
        locks = KeyedLocks()
        order: list[str] = []
        held = locks.critical("k")
        await held.__aenter__()
        tasks = []
        for name in ("w1", "w2", "w3"):
            waiting = asyncio.Event()

            @contextlib.asynccontextmanager
            async def signal(waiting=waiting):
                waiting.set()
                yield

            async def waiter(name=name, signal=signal) -> None:
                async with locks.critical("k", yielding=signal):
                    order.append(name)

            tasks.append(asyncio.create_task(waiter()))
            await waiting.wait()             # each one waits before the next arrives
        await held.__aexit__(None, None, None)
        await asyncio.gather(*tasks)
        self.assertEqual(order, ["w1", "w2", "w3"])


if __name__ == "__main__":
    unittest.main()
