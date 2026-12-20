# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.
"""The SWI-Prolog engine of the wrapper, reached through Janus in one dedicated thread.

The knowledge base of engine.pl holds the knowledge of one call at a time: calls are serialized on that thread rather than sharing
mutable state, and each one leaves nothing behind (sections #load, #search and #release of logic.solve, #construct of logic.validate).
"""
from __future__ import annotations

import asyncio
import concurrent.futures
import os
from typing import Any, List, Optional

ENGINE = os.path.join(os.path.dirname(os.path.abspath(__file__)), "engine.pl")

_THREAD = concurrent.futures.ThreadPoolExecutor(max_workers=1, thread_name_prefix="prolog")
_loaded = False


def _janus():
    """The engine, consulted once, in the Prolog thread."""
    global _loaded
    import janus_swi as janus
    if not _loaded:
        janus.consult(ENGINE)
        _loaded = True
    return janus


async def _on_engine(fn, *args):
    return await asyncio.get_running_loop().run_in_executor(_THREAD, fn, *args)


def _resource(exc: BaseException) -> bool:
    text = str(exc)
    return "resource_error" in text or "Stack limit" in text or "not enough resources" in text.lower()


def _construct(facts, rules, conditions) -> Optional[str]:
    janus = _janus()
    try:
        ok = janus.query_once("ld_engine:ld_build(F, R, C)", {"F": facts, "R": rules, "C": conditions})["truth"]
    except Exception as exc:                                         # noqa: BLE001  the engine refused the terms
        return str(exc)[:300]
    return None if ok else "the engine could not construct the terms of the problem"


async def construct(facts, rules, conditions) -> Optional[str]:
    """#construct: the terms built by the engine, nothing asserted, no query run. The failure message, else None."""
    return await _on_engine(_construct, facts, rules, conditions)


def _search(facts, rules, conditions, returned, limit: int, seconds: float) -> List[Any]:
    janus = _janus()
    try:
        # <brique:section id="#load">
        if not janus.query_once("ld_engine:ld_load(F, R)", {"F": facts, "R": rules})["truth"]:                    # #load
            raise RuntimeError("the engine refused to load the problem")
        # <brique:section id="#search">
        out = janus.query_once("ld_engine:ld_solve(C, Ret, L, S, O)",                                          # #search
                               {"C": conditions, "Ret": returned, "L": limit, "S": seconds})
        if not out["truth"]:
            raise RuntimeError("the engine could not run the query")
        return out["O"]
    except Exception as exc:                                         # noqa: BLE001
        if _resource(exc):
            return ["resource", []]
        raise
    finally:
        # <brique:section id="#release">
        janus.query_once("ld_engine:ld_reset")                        # #release: on every path


async def search(facts, rules, conditions, returned, limit: int, seconds: float) -> List[Any]:
    """#load, #search, #release: [stopped, tuples], stopped done | timeout | resource; at most limit + 1 tuples."""
    return await _on_engine(_search, facts, rules, conditions, returned, limit, seconds)
