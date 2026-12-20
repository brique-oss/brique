"""Common interfaces exposed to contractual tests."""
from __future__ import annotations

import asyncio
import threading
from contextlib import asynccontextmanager
from dataclasses import dataclass
from typing import Any, AsyncIterator


_real_port: Any = None
_real_loop: asyncio.AbstractEventLoop | None = None
_real_bindings = 0
_real_lock = threading.Lock()


def bind_real_engine(port: Any, loop: asyncio.AbstractEventLoop) -> None:
    global _real_port, _real_loop, _real_bindings
    with _real_lock:
        if _real_port is not None and (_real_port is not port or _real_loop is not loop):
            raise RuntimeError("a different real-engine connection is already bound")
        _real_port, _real_loop = port, loop
        _real_bindings += 1


def unbind_real_engine() -> None:
    global _real_port, _real_loop, _real_bindings
    with _real_lock:
        _real_bindings = max(0, _real_bindings - 1)
        if _real_bindings == 0:
            _real_port, _real_loop = None, None


class RealEngine:
    """The validator wrapper's authenticated connection to the current Instance.

    Tests execute in a worker thread. Calls are scheduled on the wrapper loop so
    they retain the normal Intention/Response protocol and security decisions.
    """
    kind = "real"

    def __init__(self) -> None:
        if _real_port is None or _real_loop is None:
            raise RuntimeError("the real engine is available only during capacity.validate")

    async def _invoke(self, method: str, *args: Any, **kwargs: Any) -> Any:
        assert _real_port is not None and _real_loop is not None
        concurrent = asyncio.run_coroutine_threadsafe(getattr(_real_port, method)(*args, **kwargs), _real_loop)
        return await asyncio.wrap_future(concurrent)

    async def call_capacity(self, ref: str, params: dict[str, Any], **kwargs: Any) -> dict[str, Any]:
        return await self._invoke("call_capacity", ref, params, **kwargs)

    async def call_capacity_response(self, ref: str, params: dict[str, Any], **kwargs: Any) -> dict[str, Any]:
        return await self._invoke("call_capacity_response", ref, params, **kwargs)

    async def matter_read(self, matter_id: str, context: str | None = None) -> Any:
        return await self._invoke("matter_read", matter_id, context)

    async def matter_write(
        self, matter_id: str, *, content: dict[str, Any], expected_revision: int | None = None,
        context: str | None = None,
    ) -> int:
        return await self._invoke(
            "matter_write", matter_id, content=content, expected_revision=expected_revision, context=context,
        )

    async def matter_create(
        self, matter_id: str, descriptor: dict[str, Any], content: dict[str, Any], context: str | None = None,
    ) -> int:
        return await self._invoke("matter_create", matter_id, descriptor, content, context=context)

    async def matter_delete(self, matter_id: str, context: str | None = None) -> None:
        await self._invoke("matter_delete", matter_id, context=context)

    async def drain(self) -> None:
        return None


@dataclass
class Experiment:
    """Owns technical resources created by one test experiment."""
    engine: Any

    async def __aenter__(self) -> Any:
        enter = getattr(self.engine, "start", None)
        if enter is not None:
            await enter()
        return self.engine

    async def __aexit__(self, _type, _value, _traceback) -> None:
        close = getattr(self.engine, "close", None)
        if close is not None:
            await close()


@asynccontextmanager
async def experiment(engine: Any) -> AsyncIterator[Any]:
    async with Experiment(engine) as active:
        yield active
