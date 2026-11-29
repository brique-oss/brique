# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""The parameters of a call as plain values: the runtime gives a Params whose transit forms are resolved by value(name)."""
from __future__ import annotations

from typing import Any


async def value(params: Any, name: str) -> Any:
    """The value of a parameter, None when it was not given (Params is a dict: the key says it)."""
    if not params or name not in params:
        return None
    resolve = getattr(params, "value", None)
    if callable(resolve):
        return await resolve(name)
    return params[name]


def bounded(raw: Any, name: str, default: int, high: int) -> int:
    """A positive integer at most high, or default when absent; ValueError otherwise."""
    if raw is None:
        return default
    if not isinstance(raw, int) or isinstance(raw, bool) or raw < 1 or raw > high:
        raise ValueError(f"{name} is a positive integer, at most {high}")
    return raw
