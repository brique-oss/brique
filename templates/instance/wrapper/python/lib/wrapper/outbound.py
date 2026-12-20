# Copyright 2026 Nicolas Cassan
#
# Licensed under the Apache License, Version 2.0 (the "License");
# you may not use this file except in compliance with the License.
# You may obtain a copy of the License at
#
#     http://www.apache.org/licenses/LICENSE-2.0
#
# Unless required by applicable law or agreed to in writing, software
# distributed under the License is distributed on an "AS IS" BASIS,
# WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
# See the License for the specific language governing permissions and
# limitations under the License.

from __future__ import annotations

import asyncio
from typing import Any

from . import duration
from .busy import busy_attempts as default_busy_attempts, busy_pause_s, is_busy
from .constants import KIND_INTENTION, TYPE_EXECUTION
from .execution import current_delegation, current_intention
from .util import new_id, utc_now_rfc3339


class OutboundIntentionAPI:
    """
    from_context and from_cap default to "" for convenience, but that
    default is only safe when this wrapper is owned by, and lives in, the
    exact same context as the capacity issuing the call. The engine stamps
    an empty from_context with the wrapper's own boundary context; a
    non-empty from_context is instead preserved as the internal path it
    already names. A wrapper SHARED across several contexts (one process
    invoked on behalf of capacities declared in different child contexts —
    see photographie/code/import for the pattern) MUST pass the caller's own
    relative context name explicitly, or a sub-intention's response can
    never be routed back to it.

    from_cap has the same trap even in a single-context wrapper: the engine
    resolves a response by looking up from_cap as a real, existing capacity
    name (it is never a free-text label). Passing a generic placeholder
    instead of the exact name of the capacity currently executing silently
    breaks response routing — the call hangs until timeout, then fails with
    a misleading "unknown response.To.cap" error rather than anything
    pointing at from_cap itself.

    Always pass both explicitly: from_context as this capacity's own
    relative context name, from_cap as this capacity's own exact name.
    """

    def __init__(self, runtime: "WrapperRuntime") -> None:
        self.runtime = runtime

    def _security_fields(self, correlation: dict[str, Any] | None) -> tuple[dict[str, Any], dict[str, Any]]:
        if not current_delegation.get():
            identity = self.runtime.wrapper_identity()
            if correlation and (
                str(correlation.get("root_intention_id", "")).strip()
                or str(correlation.get("parent_intention_id", "")).strip()
            ):
                return identity, correlation
            # A local/UI call does not necessarily carry a delegation handle, but
            # outbound work performed while serving it is still causally derived
            # from that capacity execution. Keep authority and causality separate:
            # use the wrapper identity while inheriting the active trace chain.
            parent = current_intention.get()
            if isinstance(parent, dict):
                parent_id = str(parent.get("intention_id", "")).strip()
                inherited = parent.get("correlation") if isinstance(parent.get("correlation"), dict) else {}
                root_id = str(inherited.get("root_intention_id", "")).strip() or parent_id
                if parent_id and root_id:
                    return identity, {"root_intention_id": root_id, "parent_intention_id": parent_id}
            return identity, {"root_intention_id": "", "parent_intention_id": ""}
        parent = current_intention.get()
        if not isinstance(parent, dict):
            raise RuntimeError("delegated outbound call has no current parent intention")
        parent_id = str(parent.get("intention_id", "")).strip()
        inherited = parent.get("correlation") if isinstance(parent.get("correlation"), dict) else {}
        root_id = str(inherited.get("root_intention_id", "")).strip() or parent_id
        if not parent_id or not root_id:
            raise RuntimeError("delegated outbound call has an invalid parent intention")
        return {}, {"root_intention_id": root_id, "parent_intention_id": parent_id}

    async def emit_intention(
        self,
        *,
        to_context: str,
        to_cap: str,
        to_type: str,
        from_context: str = "",
        from_cap: str = "",
        from_type: str = TYPE_EXECUTION,
        params: dict[str, Any] | None = None,
        matters: list[dict[str, Any]] | None = None,
        await_response: bool = False,
        correlation: dict[str, Any] | None = None,
    ) -> str:
        intention_id = new_id()
        identity, correlation = self._security_fields(correlation)
        message = {
            "kind": KIND_INTENTION,
            "ts": utc_now_rfc3339(),
            "intention": {
                "intention_id": intention_id,
                "await_response": await_response,
                "to": {
                    "context": to_context,
                    "cap": to_cap,
                    "type": to_type,
                },
                "from": {
                    "context": from_context,
                    "cap": from_cap,
                    "type": from_type,
                },
                "identity": identity,
                "params": params or {},
                "matters": matters or [],
                "correlation": correlation,
            },
        }
        await self.runtime.send_message(message)
        return intention_id

    async def emit_and_wait(self, *, busy_attempts: int | None = None, **kwargs: Any) -> dict[str, Any]:
        """Send an intention and wait for its response. A callee that refuses it because it is busy is asked again
        (``busy_attempts`` in all, BRIQUE_BUSY_ATTEMPTS by default), after a growing pause that does not hold an execution slot.
        A timeout is never retried."""
        attempts = default_busy_attempts() if busy_attempts is None else max(1, busy_attempts)
        for attempt in range(attempts):
            message = await self._emit_and_wait_once(**kwargs)
            body = message.get("response") if isinstance(message, dict) else None
            if attempt == attempts - 1 or not is_busy(body or {}):
                return message
            await self._pause(busy_pause_s(attempt))
        raise AssertionError("unreachable")

    async def _pause(self, seconds: float) -> None:
        scheduler = getattr(self.runtime, "scheduler", None)
        if scheduler is None:
            await asyncio.sleep(seconds)
            return
        async with scheduler.yielding():
            await asyncio.sleep(seconds)

    async def _emit_and_wait_once(
        self,
        *,
        to_context: str,
        to_cap: str,
        to_type: str,
        from_context: str = "",
        from_cap: str = "",
        from_type: str = TYPE_EXECUTION,
        params: dict[str, Any] | None = None,
        matters: list[dict[str, Any]] | None = None,
        timeout_s: float | None = None,
        correlation: dict[str, Any] | None = None,
    ) -> dict[str, Any]:
        intention_id = new_id()
        identity, correlation = self._security_fields(correlation)
        pending = await self.runtime.correlator.register(intention_id)
        message = {
            "kind": KIND_INTENTION,
            "ts": utc_now_rfc3339(),
            "intention": {
                "intention_id": intention_id,
                "await_response": True,
                "to": {
                    "context": to_context,
                    "cap": to_cap,
                    "type": to_type,
                },
                "from": {
                    "context": from_context,
                    "cap": from_cap,
                    "type": from_type,
                },
                "identity": identity,
                "params": params or {},
                "matters": matters or [],
                "correlation": correlation,
            },
        }
        if timeout_s is None:
            timeout_s = duration.call_silence_s()      # a silent call is given up (Wrapper.md §9.1)
        try:
            await self.runtime.send_message(message)
            scheduler = getattr(self.runtime, "scheduler", None)
            if scheduler is None:
                return await pending.wait(timeout_s)
            async with scheduler.yielding():      # waiting for an answer does not hold an execution slot
                return await pending.wait(timeout_s)
        finally:
            await self.runtime.correlator.unregister(intention_id, pending)
