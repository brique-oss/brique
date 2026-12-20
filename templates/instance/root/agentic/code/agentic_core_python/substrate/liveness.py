from __future__ import annotations

import asyncio
from typing import Dict

# Process-local liveness of cognitive runs. It is deliberately NOT durable: after a crash the
# set is empty, so a runtime that still says running/waiting names an orphan run, which is
# exactly what recovery has to detect. The durable truth stays in the runtime Matter.

_live: Dict[str, str] = {}
_events: Dict[str, asyncio.Event] = {}


def mark_live(continuity_id: str, run_id: str) -> None:
    _live[continuity_id] = run_id
    _events.setdefault(continuity_id, asyncio.Event())


def drop_live(continuity_id: str, run_id: str) -> None:
    if _live.get(continuity_id) == run_id:
        _live.pop(continuity_id, None)
        event = _events.pop(continuity_id, None)
        if event is not None:
            event.set()                  # an activation waiting for this run learns that it ended


def is_live(continuity_id: str, run_id) -> bool:
    return bool(run_id) and _live.get(continuity_id) == run_id


def owner_of(run_id) -> str:
    """The wrapper that holds a run, as its run_id says (run_<hex>@<wrapper>); "" when it does not say."""
    return run_id.rsplit("@", 1)[1] if isinstance(run_id, str) and "@" in run_id else ""


async def is_alive(port, continuity_id: str, run_id) -> bool:
    """Is the run alive? Known here, or asked to the wrapper that holds it when that is another one (the capacities of /root/agentic may
    run in agentic_core_python and agentic_core_rust: each knows only its own runs). A wrapper that cannot be asked now (busy, a timeout)
    may still hold it: the run is taken as alive, never stolen; one that answers that it does not know the run holds no such run.
    A run is dead only on a positive answer (review X3-13): `live` false, or `not_found` (no wrapper of that name serves the
    question). Any other refusal (a policy, `internal`, `unavailable`) says nothing about the run, which stays alive."""
    if is_live(continuity_id, run_id):
        return True
    owner, here = owner_of(run_id), str(getattr(port, "wrapper_name", "") or "")
    if not owner or not here or owner == here:
        return False
    from .errors import AgenticError, BusyError
    from .ids import CONTEXT
    try:
        answer = await port.call_capacity(f"{CONTEXT}/runtime/liveness.{owner}", {"continuity_id": continuity_id, "run_id": run_id})
    except (BusyError, asyncio.TimeoutError):
        return True
    except AgenticError as error:
        return error.code != "not_found"
    return answer.get("live") is not False


def notify(continuity_id: str) -> None:
    """Tell a live waiting run that durable state changed (an optimization; polling is the fallback)."""
    event = _events.get(continuity_id)
    if event is not None:
        event.set()


async def wait_change(continuity_id: str, timeout_s: float) -> None:
    event = _events.get(continuity_id)
    if event is None:
        await asyncio.sleep(timeout_s)
        return
    try:
        await asyncio.wait_for(event.wait(), timeout=timeout_s)
    except asyncio.TimeoutError:
        pass
    event.clear()
