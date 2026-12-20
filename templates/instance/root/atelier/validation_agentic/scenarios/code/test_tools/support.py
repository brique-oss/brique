"""Minimal access of the test tools to the Brique world (outbound intentions) and the shared
state they use: the matters of the test context. Test infrastructure only."""
from __future__ import annotations

from datetime import datetime, timezone
from wrapper.matter_client import MatterClient
from typing import Any, Callable, Dict, Optional, Tuple

CONTEXT = "/root/atelier/validation_agentic/scenarios"
RETRIES = 40


def now() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")


class EngineError(Exception):
    def __init__(self, code: str, reason: str, message: str) -> None:
        super().__init__(f"{code}/{reason}: {message}")
        self.code, self.reason = code, reason


class Port:
    def __init__(self, runtime, from_cap: str) -> None:
        self.runtime, self.from_cap = runtime, from_cap
        self.matters = MatterClient(runtime, CONTEXT, from_cap=from_cap, timeout_s=30.0)

    async def call(self, cap: str, params: Dict[str, Any], *, to_type: str = "matter", context: str = CONTEXT, timeout_s: float = 30.0) -> Dict[str, Any]:
        message = await self.runtime.outbound.emit_and_wait(
            to_context=context, to_cap=cap, to_type=to_type, from_context="", from_cap=self.from_cap,
            params=params, timeout_s=timeout_s)
        body = message.get("response", {})       # the runtime correlator swallows `running`: this is the final answer
        if body.get("status") == "error":
            err = body.get("error") or {}
            raise EngineError(str(err.get("code", "")), str((err.get("details") or {}).get("reason", "")), str(err.get("message", "")))
        return body.get("payload") or {}

    async def read(self, matter_id: str) -> Tuple[Dict[str, Any], int]:
        """The content of a test Matter and its guarded revision."""
        view = await self.matters.read(matter_id)
        return view.content, view.revision

    async def update(self, matter_id: str, fn: Callable[[Dict[str, Any]], Tuple[Optional[Dict[str, Any]], Any]]) -> Any:
        return await self.matters.update(matter_id, fn, attempts=RETRIES)


async def record_tool_call(port: Port, tool: str, params: Any, state: str = "start") -> int:
    def fn(f):
        calls = f.setdefault("calls", [])
        starts = sum(1 for c in calls if c["tool"] == tool and c["state"] == "start")
        # A long-running tool records start then done: both entries carry the
        # same rank. Immediate tools record only done/failed, so their rank is
        # the number of completed invocations rather than always one.
        if state != "start" and starts:
            rank = starts
        else:
            rank = 1 + sum(1 for c in calls if c["tool"] == tool and c["state"] == state)
        calls.append({"tool": tool, "state": state, "params": params, "call_index": rank, "at": now()})
        return f, rank
    return await port.update("tool_calls", fn)
