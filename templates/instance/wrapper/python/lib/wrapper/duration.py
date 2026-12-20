# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""How long a capacity may run, and how long an awaited call may stay silent (Wrapper.md §9.1).

A capacity bounds its own run: past its maximum duration the caller is answered ``timeout`` at once, a ``running`` of the call is not sent
any more, the task of the capacity is cancelled, and a result it still returns is dropped. The bound is the one its descriptor declares
(``brique.max_duration_s``), passed by the engine in ``BRIQUE_CAPACITY_MAX_DURATION_MS``, or ``BRIQUE_MAX_DURATION_MS``.
"""

from __future__ import annotations

import contextvars
import json
import os
from typing import Any

from . import settings


class CallState:
    """One capacity call: set ``over`` once its final answer has left, so that no ``running`` follows it."""

    __slots__ = ("over",)

    def __init__(self) -> None:
        self.over = False


# The capacity call being served; a heartbeat task copies it with the context, so it sees the end of the call.
current_call: contextvars.ContextVar[CallState | None] = contextvars.ContextVar("current_call", default=None)


def capacity_durations(raw: str) -> dict[str, float]:
    """``BRIQUE_CAPACITY_MAX_DURATION_MS`` read as capacity key -> seconds. An invalid value or entry is ignored, like a tolerant
    setting: the capacity then runs with ``BRIQUE_MAX_DURATION_MS``."""
    try:
        values: Any = json.loads(raw) if raw else {}
    except ValueError:
        return {}
    if not isinstance(values, dict):
        return {}
    return {
        key: value / 1000.0
        for key, value in values.items()
        if isinstance(value, int) and not isinstance(value, bool) and value > 0
    }


def capacity_key(context: str, name: str) -> str:
    """The key of a capacity in ``BRIQUE_CAPACITY_MAX_DURATION_MS``: its name, prefixed by its rel_ctx and a ``/`` when it has one."""
    context = (context or "").strip("/")
    return f"{context}/{name}" if context else name


_durations: dict[str, float] | None = None


def max_duration_s(context: str, name: str) -> float:
    """The longest run of one capacity, in seconds."""
    global _durations
    if _durations is None:
        _durations = capacity_durations(os.environ.get("BRIQUE_CAPACITY_MAX_DURATION_MS", ""))
    declared = _durations.get(capacity_key(context, name))
    return declared if declared is not None else settings.value("BRIQUE_MAX_DURATION_MS") / 1000.0


def reset() -> None:
    """Forget the bounds read from the environment (for the tests)."""
    global _durations
    _durations = None


def call_silence_s() -> float:
    """How long an awaited call may hear nothing (no answer and no ``running``) before it is given up (``BRIQUE_CALL_SILENCE_MS``)."""
    return settings.value("BRIQUE_CALL_SILENCE_MS") / 1000.0
